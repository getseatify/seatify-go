package seatify

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	defaultDistributionBaseURL = "https://dist.seatify.dev"
	maxFingerprintLength       = 1024
)

// DistributionClientConfig configures a [DistributionClient]. ProductID, SigningKeyID and SigningKeys
// are required.
type DistributionClientConfig struct {
	// ProductID is the ID of the product.
	ProductID string

	// SigningKeyID is the ID of the embedded key that Seatify signs the answers with. Use the ID of
	// the newest key in SigningKeys.
	SigningKeyID string

	// SigningKeys are the embedded public keys. Each key ID maps to an Ed25519 public key in
	// Base64. Keep an old key in the map after a rotation, because a file keeps the signature of the
	// key that was active when its upload finished.
	SigningKeys map[string]string

	// BaseURL is the address of the Distribution API. The default is https://dist.seatify.dev.
	BaseURL string

	// HTTPClient sends the requests. The default client stops waiting after 60 seconds.
	HTTPClient *http.Client

	// MaxClockSkew is the largest difference between the signed date of an answer and the clock of
	// the device. The client does not check the date when the value is zero. The signature of each
	// answer covers the new nonce of its request, so an old answer cannot be used again.
	MaxClockSkew time.Duration
}

// DistributionClient sends requests to the Distribution API. It verifies the signature of every
// answer before it reads the answer. It is safe to use from several goroutines.
type DistributionClient struct {
	productID    string
	signingKeyID string
	baseURL      *url.URL
	httpClient   *http.Client
	verifier     responseVerifier
	newNonce     func() string
	now          func() time.Time
}

// NewDistributionClient creates a client. It returns [ErrInvalidSigningKey] when an embedded key is
// not a Base64 Ed25519 public key, or when SigningKeys has no key with the ID SigningKeyID.
func NewDistributionClient(config DistributionClientConfig) (*DistributionClient, error) {
	if _, found := config.SigningKeys[config.SigningKeyID]; !found {
		return nil, &InvalidSigningKeyError{KeyID: config.SigningKeyID}
	}

	verifier, err := newResponseVerifier(config.SigningKeys, config.MaxClockSkew)
	if err != nil {
		return nil, err
	}

	if config.BaseURL == "" {
		config.BaseURL = defaultDistributionBaseURL
	}
	baseURL, err := url.Parse(config.BaseURL)
	if err != nil || baseURL.Scheme == "" || baseURL.Host == "" {
		return nil, fmt.Errorf("seatify: the base URL %q is not valid", config.BaseURL)
	}

	if config.HTTPClient == nil {
		config.HTTPClient = &http.Client{Timeout: defaultHTTPTimeout}
	}

	return &DistributionClient{
		productID:    config.ProductID,
		signingKeyID: config.SigningKeyID,
		baseURL:      baseURL,
		httpClient:   config.HTTPClient,
		verifier:     verifier,
		newNonce:     rand.Text,
		now:          time.Now,
	}, nil
}

// CheckForUpdate asks which release the application should install instead of the version that it
// runs.
//
// The check offers the newest release with a higher version that has a file for the platform and the
// architecture. It never offers a lower version. The check does not claim the license.
//
// Decide on Valid of the answer. A refused license is not an error. The method returns
// [ErrInvalidLicenseKey] when the license key is missing or not known, and [ErrProductNotFound] when
// no product has the product ID of the client.
func (c *DistributionClient) CheckForUpdate(ctx context.Context, request UpdateRequest) (UpdateCheck, error) {
	if request.Platform == "" {
		request.Platform = buildPlatform
	}
	if request.Arch == "" {
		request.Arch = buildArchitecture()
	}
	if request.AnyPlatform {
		request.Platform, request.Arch = "", ""
	}

	// url.Values sorts the parameters. The signatures of the recorded test answers cover this order.
	var query strings.Builder
	query.WriteString("version=" + url.QueryEscape(request.Version))
	for _, parameter := range []struct{ name, value string }{
		{"channel", string(request.Channel)},
		{"constraint", request.Constraint},
		{"platform", string(request.Platform)},
		{"arch", string(request.Arch)},
		{"filetype", request.Filetype},
	} {
		if parameter.value != "" {
			query.WriteString("&" + parameter.name + "=" + url.QueryEscape(parameter.value))
		}
	}

	address := c.baseURL.JoinPath("v1/products", url.PathEscape(c.productID), "update")
	address.RawQuery = query.String()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return UpdateCheck{}, fmt.Errorf("seatify: the request cannot be created: %w", err)
	}

	if licenseKey := strings.ToUpper(strings.TrimSpace(request.LicenseKey)); licenseKey != "" {
		// No license key has a control character. The HTTP client refuses such a header, and the
		// error would look like a network error.
		if strings.ContainsFunc(licenseKey, unicode.IsControl) {
			return UpdateCheck{}, ErrInvalidLicenseKey
		}
		req.Header.Set("Seatify-License-Key", licenseKey)

		if request.Device != nil {
			if fingerprint := strings.TrimSpace(request.Device.Fingerprint); isHeaderFingerprint(fingerprint) {
				req.Header.Set("Seatify-Device-Fingerprint", fingerprint)
			}
		}
	}

	var answer struct {
		Valid   *bool         `json:"valid"`
		Reason  LicenseReason `json:"reason"`
		Current string        `json:"current"`
		Update  *Update       `json:"update"`
	}

	signedAt, err := c.send(req, &answer)
	if err != nil {
		return UpdateCheck{}, err
	}

	if answer.Valid == nil || answer.Current == "" || answer.Update != nil && !answer.Update.isComplete() {
		return UpdateCheck{}, ErrUnreadableAnswer
	}

	return UpdateCheck{
		Valid:    *answer.Valid,
		Reason:   answer.Reason,
		Current:  answer.Current,
		Update:   answer.Update,
		SignedAt: signedAt,
	}, nil
}

// A header cannot carry every fingerprint that the License API accepts. The fingerprint is only for
// the activity of the license, so it must never make an update check fail.
func isHeaderFingerprint(fingerprint string) bool {
	return fingerprint != "" && len(fingerprint) <= maxFingerprintLength &&
		!strings.ContainsFunc(fingerprint, func(character rune) bool { return character < ' ' || character > '~' })
}

// Verify checks that a downloaded file is the file of the artifact and that Seatify signed it. Call
// it before the application installs the file.
//
// The method compares the SHA-256 of the file with the SHA256 of the artifact. Then it checks the
// Signature of the artifact with the embedded key that SigningKeyID names. The method reads the whole
// file, so it can take a few seconds for a large file.
//
// The method returns [ErrInvalidArtifact] when the file fails a check. Delete the file, and do not
// install it. The method also returns the error of reading the file.
func (c *DistributionClient) Verify(artifact Artifact, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return err
	}
	fileHash := hex.EncodeToString(hash.Sum(nil))
	if fileHash != artifact.SHA256 {
		return ErrInvalidArtifact
	}

	publicKey, found := c.verifier.publicKeys[artifact.SigningKeyID]
	if !found {
		return ErrInvalidArtifact
	}
	signature, err := base64.StdEncoding.DecodeString(artifact.Signature)
	if err != nil || !ed25519.Verify(publicKey, []byte("artifact/"+fileHash), signature) {
		return ErrInvalidArtifact
	}

	return nil
}

func (c *DistributionClient) send(req *http.Request, answer any) (time.Time, error) {
	nonce := c.newNonce()
	req.Header.Set("Seatify-Signing-Key", c.signingKeyID)
	req.Header.Set("Seatify-Nonce", nonce)
	req.Header.Set("User-Agent", "seatify-go/"+sdkVersion)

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
		return time.Time{}, distributionAPIError(res, body)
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

func distributionAPIError(res *http.Response, body []byte) error {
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
		return ErrInvalidLicenseKey
	case http.StatusNotFound:
		return ErrProductNotFound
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
