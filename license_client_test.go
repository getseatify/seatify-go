package seatify

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestPingSendsTheKeysAndANonce(t *testing.T) {
	server := newTestServer(pingBody)
	if _, err := newTestClient(t, server.config()).Ping(t.Context()); err != nil {
		t.Fatal(err)
	}

	req := server.requests[0]
	if req.Method != http.MethodGet || req.URL.String() != "https://license.seatify.test/v1/ping" {
		t.Errorf("The request is %s %s.", req.Method, req.URL)
	}
	for name, expected := range map[string]string{
		"Seatify-Publishable-Key": "sfy_pk_test",
		"Seatify-Signing-Key":     testKeyID,
		"Seatify-Nonce":           testNonce,
		"User-Agent":              "seatify-go/" + sdkVersion,
	} {
		if value := req.Header.Get(name); value != expected {
			t.Errorf("The header %s is %q.", name, value)
		}
	}
}

func TestEachRequestHasANewNonce(t *testing.T) {
	server := newTestServer(pingBody)
	config := server.config()
	config.MaxClockSkew = 0
	client, err := NewLicenseClient(config)
	if err != nil {
		t.Fatal(err)
	}

	for range 2 {
		if _, err := client.Ping(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	first, second := server.requests[0].Header.Get("Seatify-Nonce"), server.requests[1].Header.Get("Seatify-Nonce")
	if first == "" || first == second {
		t.Errorf("The nonces are %q and %q.", first, second)
	}
}

func TestPingReturnsTheProductAndTheSignedDate(t *testing.T) {
	ping, err := newTestClient(t, newTestServer(pingBody).config()).Ping(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	expected := Ping{Product: Product{ID: "y7gpv08uebd0aqsn", Name: "Atlas Server", Code: "ATLAS"}, SignedAt: testNow}
	if ping != expected {
		t.Errorf("The answer is %+v.", ping)
	}
}

// A real server shows the Host header that the Go client sends for an address with a port.
func TestBaseURLWithAPortSignsTheHostWithThePort(t *testing.T) {
	signer := newTestServer(pingBody)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		answer := signing{
			key:       signer.key,
			keyID:     testKeyID,
			algorithm: "ed25519",
			headers:   signedHeaders,
			method:    req.Method,
			target:    req.RequestURI,
			host:      req.Host,
			date:      testNow,
			nonce:     req.Header.Get("Seatify-Nonce"),
			body:      pingBody,
		}.sign()
		maps.Copy(w.Header(), answer.header)
		w.Write([]byte(answer.body))
	}))
	defer server.Close()

	config := signer.config()
	config.BaseURL = server.URL + "/"
	config.HTTPClient = nil

	if _, err := newTestClient(t, config).Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestSignedBodyThatIsNotTheExpectedJSONIsUnreadable(t *testing.T) {
	for _, body := range []string{"{}", "[]", "pong", ""} {
		_, err := newTestClient(t, newTestServer(body).config()).Ping(t.Context())
		if !errors.Is(err, ErrUnreadableAnswer) {
			t.Errorf("The body %q gives the error %v.", body, err)
		}
	}
}

func TestErrorStatus(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		retryAfter string
		expected   error
		check      func(error) bool
	}{
		{
			name: "400 with fields", status: 400,
			body:     `{"message":"The submitted details are not valid.","errors":{"device.fingerprint":"A fingerprint is required."}}`,
			expected: ErrInvalidRequest,
			check: func(err error) bool {
				var invalid *InvalidRequestError
				return errors.As(err, &invalid) && invalid.Message == "The submitted details are not valid." &&
					maps.Equal(invalid.Fields, map[string]string{"device.fingerprint": "A fingerprint is required."})
			},
		},
		{
			name: "400 without fields", status: 400,
			body:     `{"message":"The signing key is not known."}`,
			expected: ErrInvalidRequest,
			check: func(err error) bool {
				var invalid *InvalidRequestError
				return errors.As(err, &invalid) && invalid.Message == "The signing key is not known." && len(invalid.Fields) == 0
			},
		},
		{
			name: "401", status: 401,
			body:     `{"message":"The publishable key is not valid."}`,
			expected: ErrInvalidPublishableKey,
		},
		{
			name: "429 with seconds", status: 429, retryAfter: "30",
			body:     `{"message":"There are too many requests. Try again later."}`,
			expected: ErrRateLimited,
			check: func(err error) bool {
				var limited *RateLimitedError
				return errors.As(err, &limited) && limited.RetryAfter == 30*time.Second
			},
		},
		{
			name: "429 with too many seconds", status: 429, retryAfter: "99999999999999999999999",
			body:     `{"message":"There are too many requests. Try again later."}`,
			expected: ErrRateLimited,
			check: func(err error) bool {
				var limited *RateLimitedError
				return errors.As(err, &limited) && limited.RetryAfter > maxRetryAfter
			},
		},
		{
			name: "429 without seconds", status: 429,
			body:     `{"message":"There are too many requests. Try again later."}`,
			expected: ErrRateLimited,
			check: func(err error) bool {
				var limited *RateLimitedError
				return errors.As(err, &limited) && limited.RetryAfter == 0
			},
		},
		{
			name: "500", status: 500,
			body:     `{"message":"Internal Server Error"}`,
			expected: ErrUnexpectedStatus,
			check: func(err error) bool {
				var unexpected *UnexpectedStatusError
				return errors.As(err, &unexpected) && *unexpected == UnexpectedStatusError{StatusCode: 500, Message: "Internal Server Error"}
			},
		},
		{
			name: "502 without JSON", status: 502,
			body:     "<html>Bad Gateway</html>",
			expected: ErrUnexpectedStatus,
			check: func(err error) bool {
				var unexpected *UnexpectedStatusError
				return errors.As(err, &unexpected) && *unexpected == UnexpectedStatusError{StatusCode: 502, Message: "Bad Gateway"}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := newTestServer("").config()
			config.HTTPClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				header := http.Header{}
				if test.retryAfter != "" {
					header.Set("Retry-After", test.retryAfter)
				}
				return newTestResponse(req, test.status, header, test.body), nil
			})

			_, err := newTestClient(t, config).Ping(t.Context())

			if !errors.Is(err, test.expected) {
				t.Fatalf("The error is %v.", err)
			}
			if test.check != nil && !test.check(err) {
				t.Errorf("The error has other data: %#v.", err)
			}
		})
	}
}

func TestNetworkErrorKeepsItsCause(t *testing.T) {
	cause := errors.New("no route to host")
	config := newTestServer("").config()
	config.HTTPClient.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, cause })

	_, err := newTestClient(t, config).Ping(t.Context())

	var network *NetworkError
	if !errors.Is(err, ErrNetwork) || !errors.Is(err, cause) || !errors.As(err, &network) {
		t.Errorf("The error is %v.", err)
	}
}

func TestCancelledRequestIsANetworkError(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	config := newTestServer("").config()
	config.HTTPClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) { return nil, req.Context().Err() })

	_, err := newTestClient(t, config).Ping(ctx)

	if !errors.Is(err, ErrNetwork) || !errors.Is(err, context.Canceled) {
		t.Errorf("The error is %v.", err)
	}
}

func TestSigningKeyThatIsNotValidIsRefused(t *testing.T) {
	for name, signingKeys := range map[string]map[string]string{
		"no key with the ID": {"other": "teQpoPCaWx9H9XbqwFTozaP4ykLRQWupfQPWiQePQ9g="},
		"not Base64":         {testKeyID: "not base64"},
		"too short":          {testKeyID: "AAAA"},
		"no keys":            nil,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewLicenseClient(LicenseClientConfig{PublishableKey: "sfy_pk_test", SigningKeyID: testKeyID, SigningKeys: signingKeys})

			var invalid *InvalidSigningKeyError
			if !errors.Is(err, ErrInvalidSigningKey) || !errors.As(err, &invalid) || invalid.KeyID != testKeyID {
				t.Errorf("The error is %v.", err)
			}
		})
	}
}

func TestDefaultConfiguration(t *testing.T) {
	client, err := NewLicenseClient(LicenseClientConfig{
		SigningKeyID: testKeyID,
		SigningKeys:  map[string]string{testKeyID: encodedPublicKey(newTestKey(1))},
	})
	if err != nil {
		t.Fatal(err)
	}

	if client.baseURL.String() != "https://license.seatify.dev" || client.httpClient.Timeout != time.Minute || client.verifier.maxClockSkew != 0 {
		t.Errorf("The client is %+v.", client)
	}
	if client.deviceIdentity != (SystemDeviceIdentity{}) {
		t.Errorf("The device identity is %+v.", client.deviceIdentity)
	}
}

func TestBaseURLThatIsNotValidIsRefused(t *testing.T) {
	for _, baseURL := range []string{"license.seatify.test", "https://", "https://a b"} {
		config := newTestServer("").config()
		config.BaseURL = baseURL

		if _, err := NewLicenseClient(config); err == nil || !strings.Contains(err.Error(), "base URL") {
			t.Errorf("The base URL %q gives the error %v.", baseURL, err)
		}
	}
}

func TestSDKVersionIsASemanticVersion(t *testing.T) {
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(sdkVersion) {
		t.Errorf("The version is %q.", sdkVersion)
	}
}
