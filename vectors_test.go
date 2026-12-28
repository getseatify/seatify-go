package seatify

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type vectorRequest struct {
	Method         string `json:"method"`
	URL            string `json:"url"`
	PublishableKey string `json:"publishable_key"`
	SigningKeyID   string `json:"signing_key_id"`
	Nonce          string `json:"nonce"`
	LicenseKey     string `json:"license_key"`
}

type vectorResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
}

type recordedVector struct {
	Request          vectorRequest  `json:"request"`
	SigningPublicKey string         `json:"signing_public_key"`
	Response         vectorResponse `json:"response"`
}

func (r vectorResponse) header() http.Header {
	header := http.Header{}
	for name, value := range r.Headers {
		header.Set(name, value)
	}
	return header
}

func readVector(t *testing.T, path string, vector any) {
	t.Helper()

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(content, vector); err != nil {
		t.Fatal(err)
	}
}

func vectorPaths(t *testing.T, folder string) []string {
	t.Helper()

	paths, err := filepath.Glob(filepath.Join("testdata", "vectors", folder, "*.json"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("The folder %s has no test data: %v", folder, err)
	}
	return paths
}

func newVectorClient(t *testing.T, request vectorRequest, signingKeys map[string]string, response vectorResponse) *LicenseClient {
	t.Helper()

	requestURL, err := url.Parse(request.URL)
	if err != nil {
		t.Fatal(err)
	}

	client, err := NewLicenseClient(LicenseClientConfig{
		PublishableKey: request.PublishableKey,
		SigningKeyID:   request.SigningKeyID,
		SigningKeys:    signingKeys,
		BaseURL:        requestURL.Scheme + "://" + requestURL.Host,
		HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method != request.Method || req.URL.String() != request.URL {
				t.Errorf("The request is %s %s.", req.Method, req.URL)
			}
			if req.Header.Get("Seatify-Publishable-Key") != request.PublishableKey ||
				req.Header.Get("Seatify-Signing-Key") != request.SigningKeyID ||
				req.Header.Get("Seatify-Nonce") != request.Nonce {
				t.Errorf("The headers are %v.", req.Header)
			}
			return newTestResponse(req, response.Status, response.header(), response.Body), nil
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	client.newNonce = func() string { return request.Nonce }

	return client
}

func TestSharedAnswers(t *testing.T) {
	for _, path := range vectorPaths(t, "answers") {
		t.Run(filepath.Base(path), func(t *testing.T) {
			var vector struct {
				Request     vectorRequest     `json:"request"`
				SigningKeys map[string]string `json:"signing_keys"`
				Response    vectorResponse    `json:"response"`
				Expected    struct {
					Error    *string    `json:"error"`
					SignedAt *time.Time `json:"signed_at"`
				} `json:"expected"`
			}
			readVector(t, path, &vector)

			ping, err := newVectorClient(t, vector.Request, vector.SigningKeys, vector.Response).Ping(t.Context())

			if vector.Expected.Error == nil {
				if err != nil {
					t.Fatal(err)
				}
				if !ping.SignedAt.Equal(*vector.Expected.SignedAt) {
					t.Errorf("The signed date is %v.", ping.SignedAt)
				}
				return
			}

			if *vector.Expected.Error != "invalidSignature" {
				t.Fatalf("The test does not know the error %s.", *vector.Expected.Error)
			}
			if !errors.Is(err, ErrInvalidSignature) {
				t.Errorf("The error is %v.", err)
			}
		})
	}
}

func TestRecordedSignatures(t *testing.T) {
	for _, path := range vectorPaths(t, "recorded") {
		if !strings.Contains(filepath.Base(path), "-200") {
			continue
		}

		t.Run(filepath.Base(path), func(t *testing.T) {
			var vector recordedVector
			readVector(t, path, &vector)
			if vector.Response.Status != http.StatusOK {
				t.Fatalf("The status is %d.", vector.Response.Status)
			}

			verifier, err := newResponseVerifier(map[string]string{vector.Request.SigningKeyID: vector.SigningPublicKey}, 0)
			if err != nil {
				t.Fatal(err)
			}
			req, err := http.NewRequest(vector.Request.Method, vector.Request.URL, nil)
			if err != nil {
				t.Fatal(err)
			}

			signedAt, err := verifier.verify(req, vector.Request.Nonce, vector.Response.header(), []byte(vector.Response.Body), time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if date := signedAt.Format(http.TimeFormat); date != vector.Response.Headers["date"] {
				t.Errorf("The signed date is %s.", date)
			}

			_, err = verifier.verify(req, "other-nonce", vector.Response.header(), []byte(vector.Response.Body), time.Now())
			if !errors.Is(err, ErrInvalidSignature) {
				t.Errorf("Another nonce gives the error %v.", err)
			}
		})
	}
}

func TestRecordedPing(t *testing.T) {
	tests := []struct {
		file     string
		expected error
		message  string
	}{
		{file: "ping-200.json"},
		{file: "ping-400-unknown-signing-key.json", expected: ErrInvalidRequest, message: "The signing key is not known."},
		{file: "ping-401.json", expected: ErrInvalidPublishableKey},
	}

	for _, test := range tests {
		t.Run(test.file, func(t *testing.T) {
			var vector recordedVector
			readVector(t, filepath.Join("testdata", "vectors", "recorded", test.file), &vector)
			signingKeys := map[string]string{vector.Request.SigningKeyID: vector.SigningPublicKey}

			ping, err := newVectorClient(t, vector.Request, signingKeys, vector.Response).Ping(t.Context())

			if test.expected == nil {
				if err != nil {
					t.Fatal(err)
				}
				if expected := (Product{ID: "y7gpv08uebd0aqsn", Name: "Atlas Server", Code: "ATLAS"}); ping.Product != expected {
					t.Errorf("The product is %+v.", ping.Product)
				}
				return
			}

			if !errors.Is(err, test.expected) {
				t.Fatalf("The error is %v.", err)
			}
			var invalid *InvalidRequestError
			if errors.As(err, &invalid) && invalid.Message != test.message {
				t.Errorf("The message is %q.", invalid.Message)
			}
		})
	}
}
