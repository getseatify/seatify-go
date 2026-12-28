package seatify

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

const (
	defaultLicenseBaseURL = "https://license.seatify.dev"
	defaultHTTPTimeout    = 60 * time.Second
)

// LicenseClientConfig configures a [LicenseClient]. PublishableKey, SigningKeyID and SigningKeys
// are required.
type LicenseClientConfig struct {
	// PublishableKey is the publishable key of the product.
	PublishableKey string

	// SigningKeyID is the ID of the embedded key that Seatify signs the answers with. Use the ID of
	// the newest key in SigningKeys.
	SigningKeyID string

	// SigningKeys are the embedded public keys. Each key ID maps to an Ed25519 public key in
	// Base64. Keep an old key in the map after a rotation.
	SigningKeys map[string]string

	// BaseURL is the address of the License API. The default is https://license.seatify.dev.
	BaseURL string

	// HTTPClient sends the requests. The default client stops waiting after 60 seconds.
	HTTPClient *http.Client

	// MaxClockSkew is the largest difference between the signed date of an answer and the clock of
	// the device. The client does not check the date when the value is zero. The signature of each
	// answer covers the new nonce of its request, so an old answer cannot be used again.
	MaxClockSkew time.Duration

	// DeviceIdentity is the source of the device that the client sends. The default is
	// [SystemDeviceIdentity]. Set a [Device] to use your own fingerprint.
	DeviceIdentity DeviceIdentity

	// AppVersion is the version of the application, such as "2.4.1". The dashboard counts the
	// devices for each version.
	//
	// The client sends the details about the application and the device with a claim, a validation, a
	// heartbeat, a check-out and a trial start. The dashboard shows them, and they decide nothing
	// about the license. A detail that is empty is not sent.
	AppVersion string

	// AppBuild is the build of the application, such as "812".
	AppBuild string

	// OmitPlatform stops the client from sending the platform, the version of the operating system
	// and the architecture of the processor.
	OmitPlatform bool

	// IncludeModel sends the model of the device, such as "Mac15,3" or "XPS 15 9530".
	IncludeModel bool

	// IncludeLocale sends the preferred language of the user as a language tag, such as "de-DE".
	IncludeLocale bool
}

// LicenseClient sends requests to the License API. It verifies the signature of every answer
// before it reads the answer. It is safe to use from several goroutines.
type LicenseClient struct {
	publishableKey string
	signingKeyID   string
	baseURL        *url.URL
	httpClient     *http.Client
	verifier       responseVerifier
	deviceIdentity DeviceIdentity
	systemDetails  func() systemDetails
	newNonce       func() string
	now            func() time.Time
}

// NewLicenseClient creates a client. It returns [ErrInvalidSigningKey] when an embedded key is not
// a Base64 Ed25519 public key, or when SigningKeys has no key with the ID SigningKeyID.
func NewLicenseClient(config LicenseClientConfig) (*LicenseClient, error) {
	if _, found := config.SigningKeys[config.SigningKeyID]; !found {
		return nil, &InvalidSigningKeyError{KeyID: config.SigningKeyID}
	}

	verifier, err := newResponseVerifier(config.SigningKeys, config.MaxClockSkew)
	if err != nil {
		return nil, err
	}

	if config.BaseURL == "" {
		config.BaseURL = defaultLicenseBaseURL
	}
	baseURL, err := url.Parse(config.BaseURL)
	if err != nil || baseURL.Scheme == "" || baseURL.Host == "" {
		return nil, fmt.Errorf("seatify: the base URL %q is not valid", config.BaseURL)
	}

	if config.HTTPClient == nil {
		config.HTTPClient = &http.Client{Timeout: defaultHTTPTimeout}
	}

	if config.DeviceIdentity == nil {
		config.DeviceIdentity = SystemDeviceIdentity{}
	}

	return &LicenseClient{
		publishableKey: config.PublishableKey,
		signingKeyID:   config.SigningKeyID,
		baseURL:        baseURL,
		httpClient:     config.HTTPClient,
		verifier:       verifier,
		deviceIdentity: config.DeviceIdentity,
		systemDetails:  sync.OnceValue(func() systemDetails { return readSystemDetails(config) }),
		newNonce:       rand.Text,
		now:            time.Now,
	}, nil
}

func (c *LicenseClient) send(ctx context.Context, method, path string, requestBody, answer any) (time.Time, error) {
	var encodedBody io.Reader
	if requestBody != nil {
		encoded, err := json.Marshal(requestBody)
		if err != nil {
			return time.Time{}, fmt.Errorf("seatify: the request cannot be encoded: %w", err)
		}
		encodedBody = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL.JoinPath(path).String(), encodedBody)
	if err != nil {
		return time.Time{}, fmt.Errorf("seatify: the request cannot be created: %w", err)
	}

	nonce := c.newNonce()
	req.Header.Set("Seatify-Publishable-Key", c.publishableKey)
	req.Header.Set("Seatify-Signing-Key", c.signingKeyID)
	req.Header.Set("Seatify-Nonce", nonce)
	req.Header.Set("User-Agent", "seatify-go/"+sdkVersion)
	if requestBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	res, err := c.httpClient.Do(req)
	if err != nil {
		return time.Time{}, &NetworkError{Err: err}
	}
	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		return time.Time{}, &NetworkError{Err: err}
	}

	if res.StatusCode != http.StatusOK {
		return time.Time{}, licenseAPIError(res, body)
	}

	signedAt, err := c.verifier.verify(req, nonce, res.Header, body, c.now())
	if err != nil {
		return time.Time{}, err
	}

	if err := json.Unmarshal(body, answer); err != nil {
		return time.Time{}, ErrUnreadableAnswer
	}

	return signedAt, nil
}

func licenseAPIError(res *http.Response, body []byte) error {
	var answer struct {
		Message string            `json:"message"`
		Errors  map[string]string `json:"errors"`
	}
	if err := json.Unmarshal(body, &answer); err != nil || answer.Message == "" {
		answer.Message = http.StatusText(res.StatusCode)
	}

	switch res.StatusCode {
	case http.StatusBadRequest:
		return &InvalidRequestError{Message: answer.Message, Fields: answer.Errors}
	case http.StatusUnauthorized:
		return ErrInvalidPublishableKey
	case http.StatusTooManyRequests:
		seconds, err := strconv.ParseUint(res.Header.Get("Retry-After"), 10, 32)
		// A number that is too large must not become a short wait. ParseUint returns its largest value then.
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			seconds = 0
		}

		return &RateLimitedError{RetryAfter: time.Duration(seconds) * time.Second}
	default:
		return &UnexpectedStatusError{StatusCode: res.StatusCode, Message: answer.Message}
	}
}
