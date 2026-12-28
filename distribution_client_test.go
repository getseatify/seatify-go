package seatify

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	testProductID = "y7gpv08uebd0aqsn"
	noUpdateBody  = `{"valid":true,"reason":null,"current":"1.4.0","update":null}`
	zipArtifact   = `{"id":"art0000000000001","filename":"BEACON-1.4.0.zip","filetype":"zip","platform":"darwin","arch":"universal",` +
		`"content_type":"application/zip","size":53,"sha256":"abab","signature":"c2lnbmF0dXJl","signing_key_id":"key0000000000001",` +
		`"vendor_signature":"dmVuZG9y","url":"https://dist.seatify.test/v1/products/p/releases/1.4.0/artifacts/BEACON-1.4.0.zip"}`
	unknownArtifact = `{"id":"art0000000000002","filename":"BEACON","filetype":null,"platform":"haiku","arch":"riscv64",` +
		`"content_type":"application/octet-stream","size":7,"sha256":"cdcd","signature":"c2lnbmF0dXJl","signing_key_id":"key0000000000001",` +
		`"vendor_signature":null,"url":"https://dist.seatify.test/v1/products/p/releases/1.4.0/artifacts/BEACON"}`
	updateBody = `{"valid":true,"reason":null,"current":"1.1.0","update":{"id":"rel0000000000001","version":"1.4.0","channel":"stable",` +
		`"name":null,"notes":"Updates through Sparkle.","published_at":"2026-09-21T23:00:00Z",` +
		`"artifacts":[` + zipArtifact + `,` + unknownArtifact + `],"artifact":` + zipArtifact + `}}`
)

func newTestDistributionClient(t *testing.T, server *testServer) *DistributionClient {
	t.Helper()

	client, err := NewDistributionClient(DistributionClientConfig{
		ProductID:    testProductID,
		SigningKeyID: testKeyID,
		SigningKeys:  map[string]string{testKeyID: encodedPublicKey(server.key)},
		BaseURL:      "https://dist.seatify.test",
		HTTPClient:   &http.Client{Transport: roundTripFunc(server.answer)},
		MaxClockSkew: 5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("The client was not created: %v", err)
	}
	client.newNonce = func() string { return testNonce }
	client.now = func() time.Time { return testNow }

	return client
}

func checkForUpdateRequest(t *testing.T, request UpdateRequest) *http.Request {
	t.Helper()

	server := newTestServer(noUpdateBody)
	check, err := newTestDistributionClient(t, server).CheckForUpdate(t.Context(), request)
	if err != nil || !check.Valid {
		t.Fatalf("The answer is %+v with the error %v.", check, err)
	}

	return server.requests[0]
}

func TestUpdateCheckSendsTheVersionAndTheBuild(t *testing.T) {
	req := checkForUpdateRequest(t, UpdateRequest{Version: "1.4.0", LicenseKey: " atlas-key\n"})

	arch := runtime.GOARCH
	if arch == "386" {
		arch = "x86"
	}
	expected := "https://dist.seatify.test/v1/products/" + testProductID + "/update?version=1.4.0&platform=" + runtime.GOOS + "&arch=" + arch
	if req.Method != http.MethodGet || req.Body != nil || req.URL.String() != expected {
		t.Errorf("The request is %s %s.", req.Method, req.URL)
	}
	expectedHeader := http.Header{}
	expectedHeader.Set("Seatify-License-Key", "ATLAS-KEY")
	expectedHeader.Set("Seatify-Signing-Key", testKeyID)
	expectedHeader.Set("Seatify-Nonce", testNonce)
	expectedHeader.Set("User-Agent", "seatify-go/"+sdkVersion)
	if !reflect.DeepEqual(req.Header, expectedHeader) {
		t.Errorf("The headers are %v.", req.Header)
	}
}

func TestUpdateCheckQuery(t *testing.T) {
	tests := []struct {
		name     string
		request  UpdateRequest
		expected string
	}{
		{
			name: "every parameter",
			request: UpdateRequest{
				Version: "1.4.0", Channel: ChannelBeta, Constraint: "1", Platform: PlatformWindows, Arch: ArchAMD64, Filetype: "tar.gz",
			},
			expected: "version=1.4.0&channel=beta&constraint=1&platform=windows&arch=amd64&filetype=tar.gz",
		},
		{
			name:     "files of every platform",
			request:  UpdateRequest{Version: "1.4.0", Platform: PlatformWindows, AnyPlatform: true},
			expected: "version=1.4.0",
		},
		{
			name:     "special characters",
			request:  UpdateRequest{Version: "2.1.0-beta.1+42", Constraint: "2&channel=dev", AnyPlatform: true},
			expected: "version=2.1.0-beta.1%2B42&constraint=2%26channel%3Ddev",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if query := checkForUpdateRequest(t, test.request).URL.RawQuery; query != test.expected {
				t.Errorf("The query is %s.", query)
			}
		})
	}
}

func TestUpdateCheckSendsOnlyTheFingerprintOfTheDevice(t *testing.T) {
	longest := strings.Repeat("x", maxFingerprintLength)
	for fingerprint, sent := range map[string]string{
		testDevice.Fingerprint:    testDevice.Fingerprint,
		" custom fingerprint\r\n": "custom fingerprint",
		longest:                   longest,
		longest + "x":             "",
		"":                        "",
		" \n":                     "",
		"a\nb":                    "",
		"a\r\nSeatify-Nonce: b":   "",
		"a\x00b":                  "",
		"a\x7fb":                  "",
		"gerät-1":                 "",
		"設備":                      "",
		string([]byte{'a', 0xff}): "",
	} {
		req := checkForUpdateRequest(t, UpdateRequest{
			Version:    "1.4.0",
			LicenseKey: "ATLAS-KEY",
			Device:     &Device{Fingerprint: fingerprint, Hostname: testDevice.Hostname},
		})

		if value := req.Header.Get("Seatify-Device-Fingerprint"); value != sent {
			t.Errorf("The fingerprint %q is sent as %q.", fingerprint, value)
		}
		for name, values := range req.Header {
			if strings.Contains(strings.Join(values, " "), testDevice.Hostname) {
				t.Errorf("The header %s has the hostname.", name)
			}
		}
	}
}

func TestUpdateCheckWithoutALicenseKeySendsNoFingerprint(t *testing.T) {
	for _, licenseKey := range []string{"", " \n"} {
		req := checkForUpdateRequest(t, UpdateRequest{Version: "1.4.0", LicenseKey: licenseKey, Device: &testDevice})

		for _, name := range []string{"Seatify-License-Key", "Seatify-Device-Fingerprint"} {
			if values, found := req.Header[http.CanonicalHeaderKey(name)]; found {
				t.Errorf("The header %s is %q.", name, values)
			}
		}
	}
}

func TestLicenseKeyWithAControlCharacterIsNotSent(t *testing.T) {
	server := newTestServer(noUpdateBody)
	_, err := newTestDistributionClient(t, server).CheckForUpdate(t.Context(), UpdateRequest{Version: "1.4.0", LicenseKey: "ATLAS\nKEY"})

	if !errors.Is(err, ErrInvalidLicenseKey) || len(server.requests) != 0 {
		t.Errorf("The error is %v after %d requests.", err, len(server.requests))
	}
}

func TestSignatureOverAnotherQueryIsRefused(t *testing.T) {
	server := newTestServer(noUpdateBody)
	server.changeSigning = func(values *signing) {
		values.target = "/v1/products/" + testProductID + "/update?version=9.9.9"
	}

	_, err := newTestDistributionClient(t, server).CheckForUpdate(t.Context(), UpdateRequest{Version: "1.4.0"})
	if !errors.Is(err, ErrInvalidSignature) {
		t.Errorf("The error is %v.", err)
	}
}

func TestUpdateIsRead(t *testing.T) {
	check, err := newTestDistributionClient(t, newTestServer(updateBody)).CheckForUpdate(t.Context(), UpdateRequest{Version: "1.1.0"})
	if err != nil {
		t.Fatal(err)
	}

	zip := Artifact{
		ID:              "art0000000000001",
		Filename:        "BEACON-1.4.0.zip",
		Filetype:        "zip",
		Platform:        PlatformDarwin,
		Arch:            ArchUniversal,
		ContentType:     "application/zip",
		Size:            53,
		SHA256:          "abab",
		Signature:       "c2lnbmF0dXJl",
		SigningKeyID:    "key0000000000001",
		VendorSignature: "dmVuZG9y",
		URL:             "https://dist.seatify.test/v1/products/p/releases/1.4.0/artifacts/BEACON-1.4.0.zip",
	}
	expected := UpdateCheck{
		Valid:   true,
		Current: "1.1.0",
		Update: &Update{
			ID:          "rel0000000000001",
			Version:     "1.4.0",
			Channel:     ChannelStable,
			Notes:       "Updates through Sparkle.",
			PublishedAt: time.Date(2026, 9, 21, 23, 0, 0, 0, time.UTC),
			Artifacts: []Artifact{zip, {
				ID:           "art0000000000002",
				Filename:     "BEACON",
				Platform:     "haiku",
				Arch:         "riscv64",
				ContentType:  "application/octet-stream",
				Size:         7,
				SHA256:       "cdcd",
				Signature:    "c2lnbmF0dXJl",
				SigningKeyID: "key0000000000001",
				URL:          "https://dist.seatify.test/v1/products/p/releases/1.4.0/artifacts/BEACON",
			}},
			Artifact: &zip,
		},
		SignedAt: testNow,
	}
	if !reflect.DeepEqual(check, expected) {
		t.Errorf("The answer is %+v.", check)
	}
}

func TestUnknownChannelIsKept(t *testing.T) {
	body := strings.Replace(updateBody, `"channel":"stable"`, `"channel":"nightly"`, 1)
	check, err := newTestDistributionClient(t, newTestServer(body)).CheckForUpdate(t.Context(), UpdateRequest{Version: "1.1.0"})
	if err != nil || check.Update.Channel != "nightly" {
		t.Errorf("The answer is %+v with the error %v.", check, err)
	}
}

func TestRefusedLicenseIsAResultOfTheUpdateCheck(t *testing.T) {
	body := `{"valid":false,"reason":"suspended","current":"1.1.0","update":null}`
	check, err := newTestDistributionClient(t, newTestServer(body)).CheckForUpdate(t.Context(), UpdateRequest{Version: "1.1.0", LicenseKey: "ATLAS-KEY"})
	if err != nil {
		t.Fatal(err)
	}
	if expected := (UpdateCheck{Reason: ReasonSuspended, Current: "1.1.0", SignedAt: testNow}); check != expected {
		t.Errorf("The answer is %+v.", check)
	}
}

func TestIncompleteUpdateCheckIsUnreadable(t *testing.T) {
	for _, body := range []string{
		"{}",
		"[]",
		"",
		strings.Replace(noUpdateBody, `"valid":true,`, "", 1),
		strings.Replace(noUpdateBody, `"current":"1.4.0",`, "", 1),
		strings.Replace(updateBody, `"version":"1.4.0",`, "", 1),
		strings.Replace(updateBody, `"published_at":"2026-09-21T23:00:00Z",`, "", 1),
		strings.Replace(updateBody, `"sha256":"cdcd",`, "", 1),
		strings.Replace(updateBody, `"artifact":`+zipArtifact, `"artifact":{}`, 1),
	} {
		_, err := newTestDistributionClient(t, newTestServer(body)).CheckForUpdate(t.Context(), UpdateRequest{Version: "1.1.0"})
		if !errors.Is(err, ErrUnreadableAnswer) {
			t.Errorf("The body %q gives the error %v.", body, err)
		}
	}
}

func TestErrorStatusOfTheDistributionAPI(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		retryAfter string
		expected   error
		check      func(error) bool
	}{
		{
			name: "400", status: 400,
			body:     `{"message":"The submitted details are not valid.","errors":{"channel":"The channel must be stable, rc, beta, alpha or dev."}}`,
			expected: ErrInvalidRequest,
			check: func(err error) bool {
				var invalid *InvalidRequestError
				return errors.As(err, &invalid) && invalid.Message == "The submitted details are not valid." &&
					maps.Equal(invalid.Fields, map[string]string{"channel": "The channel must be stable, rc, beta, alpha or dev."})
			},
		},
		{name: "401 without a key", status: 401, body: `{"message":"A license key is required."}`, expected: ErrInvalidLicenseKey},
		{name: "401", status: 401, body: `{"message":"The license key is not valid."}`, expected: ErrInvalidLicenseKey},
		{name: "404", status: 404, body: `{"message":"The product was not found."}`, expected: ErrProductNotFound},
		{
			name: "429", status: 429,
			body:       `{"message":"There are too many requests. Try again later."}`,
			retryAfter: "12",
			expected:   ErrRateLimited,
			check: func(err error) bool {
				var limited *RateLimitedError
				return errors.As(err, &limited) && limited.RetryAfter == 12*time.Second
			},
		},
		{
			name: "429 with too many seconds", status: 429,
			body:       `{"message":"There are too many requests. Try again later."}`,
			retryAfter: "99999999999999999999999",
			expected:   ErrRateLimited,
			check: func(err error) bool {
				var limited *RateLimitedError
				return errors.As(err, &limited) && limited.RetryAfter > maxRetryAfter
			},
		},
		{
			name: "500", status: 500,
			body:     `<html></html>`,
			expected: ErrUnexpectedStatus,
			check: func(err error) bool {
				var unexpected *UnexpectedStatusError
				return errors.As(err, &unexpected) && *unexpected == UnexpectedStatusError{StatusCode: 500, Message: "Internal Server Error"}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := newTestDistributionClient(t, newTestServer(""))
			client.httpClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				header := http.Header{}
				if test.retryAfter != "" {
					header.Set("Retry-After", test.retryAfter)
				}
				return newTestResponse(req, test.status, header, test.body), nil
			})

			_, err := client.CheckForUpdate(t.Context(), UpdateRequest{Version: "1.1.0"})
			if !errors.Is(err, test.expected) || test.check != nil && !test.check(err) {
				t.Errorf("The error is %#v.", err)
			}
		})
	}
}

func TestUpdateCheckWithoutANetwork(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	client := newTestDistributionClient(t, newTestServer(noUpdateBody))
	client.httpClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return nil, req.Context().Err()
	})

	_, err := client.CheckForUpdate(ctx, UpdateRequest{Version: "1.1.0"})
	if !errors.Is(err, ErrNetwork) || !errors.Is(err, context.Canceled) {
		t.Errorf("The error is %v.", err)
	}
}

func TestDistributionClientRefusesAnInvalidConfiguration(t *testing.T) {
	validKeys := map[string]string{testKeyID: encodedPublicKey(newTestKey(1))}
	for name, config := range map[string]DistributionClientConfig{
		"no key":      {SigningKeyID: testKeyID},
		"another key": {SigningKeyID: "otherkey00000001", SigningKeys: validKeys},
		"invalid key": {SigningKeyID: testKeyID, SigningKeys: map[string]string{testKeyID: "c2hvcnQ="}},
	} {
		if _, err := NewDistributionClient(config); !errors.Is(err, ErrInvalidSigningKey) {
			t.Errorf("%s: The error is %v.", name, err)
		}
	}

	if _, err := NewDistributionClient(DistributionClientConfig{SigningKeyID: testKeyID, SigningKeys: validKeys, BaseURL: "dist.seatify.test"}); err == nil {
		t.Error("The base URL without a scheme gives no error.")
	}

	client, err := NewDistributionClient(DistributionClientConfig{SigningKeyID: testKeyID, SigningKeys: validKeys})
	if err != nil || client.baseURL.String() != "https://dist.seatify.dev" || client.httpClient.Timeout != defaultHTTPTimeout {
		t.Errorf("The default client is %+v with the error %v.", client, err)
	}
}
