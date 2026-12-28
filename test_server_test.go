package seatify

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

const (
	testKeyID   = "testkey000000001"
	testNonce   = "test-nonce"
	testBaseURL = "https://license.seatify.test"
	pingBody    = `{"message":"pong","api":"license","product":{"id":"y7gpv08uebd0aqsn","name":"Atlas Server","code":"ATLAS"}}`
)

var testDevice = Device{Fingerprint: "test-fingerprint", Hostname: "test-mac"}

var testNow = time.Unix(1_800_000_000, 0).UTC()

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// The server signs answers the way the API does, so a test can change one part of a signed answer.
type testServer struct {
	key           ed25519.PrivateKey
	body          string
	changeSigning func(*signing)
	changeAnswer  func(*signedAnswer)
	requests      []*http.Request
}

type signing struct {
	key       ed25519.PrivateKey
	keyID     string
	algorithm string
	headers   string
	method    string
	target    string
	host      string
	date      time.Time
	nonce     string
	body      string
}

type signedAnswer struct {
	header http.Header
	body   string
}

func newTestServer(body string) *testServer {
	return &testServer{key: newTestKey(1), body: body}
}

func newTestKey(seed byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed([]byte(strings.Repeat(string(rune(seed)), ed25519.SeedSize)))
}

func encodedPublicKey(key ed25519.PrivateKey) string {
	return base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
}

func (s *testServer) config() LicenseClientConfig {
	return LicenseClientConfig{
		PublishableKey: "sfy_pk_test",
		SigningKeyID:   testKeyID,
		SigningKeys:    map[string]string{testKeyID: encodedPublicKey(s.key)},
		BaseURL:        testBaseURL,
		HTTPClient:     &http.Client{Transport: roundTripFunc(s.answer)},
		MaxClockSkew:   5 * time.Minute,
		DeviceIdentity: testDevice,
		OmitPlatform:   true,
	}
}

func (s *testServer) answer(req *http.Request) (*http.Response, error) {
	s.requests = append(s.requests, req)

	values := signing{
		key:       s.key,
		keyID:     testKeyID,
		algorithm: "ed25519",
		headers:   signedHeaders,
		method:    req.Method,
		target:    req.URL.RequestURI(),
		host:      req.URL.Host,
		date:      testNow,
		nonce:     req.Header.Get("Seatify-Nonce"),
		body:      s.body,
	}
	if s.changeSigning != nil {
		s.changeSigning(&values)
	}

	answer := values.sign()
	if s.changeAnswer != nil {
		s.changeAnswer(&answer)
	}

	return newTestResponse(req, http.StatusOK, answer.header, answer.body), nil
}

func (s signing) sign() signedAnswer {
	bodyHash := sha256.Sum256([]byte(s.body))
	digest := "sha-256=" + base64.StdEncoding.EncodeToString(bodyHash[:])
	date := s.date.UTC().Format(http.TimeFormat)

	signingString := "(request-target): " + strings.ToLower(s.method) + " " + s.target +
		"\nhost: " + s.host +
		"\ndate: " + date +
		"\ndigest: " + digest +
		"\nseatify-nonce: " + s.nonce
	signature := base64.StdEncoding.EncodeToString(ed25519.Sign(s.key, []byte(signingString)))

	header := http.Header{}
	header.Set("Date", date)
	header.Set("Digest", digest)
	header.Set("Seatify-Nonce", s.nonce)
	header.Set("Seatify-Signature", `keyid="`+s.keyID+`", algorithm="`+s.algorithm+`", signature="`+signature+`", headers="`+s.headers+`"`)

	return signedAnswer{header: header, body: s.body}
}

func newTestResponse(req *http.Request, status int, header http.Header, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func newTestClient(t *testing.T, config LicenseClientConfig) *LicenseClient {
	t.Helper()

	client, err := NewLicenseClient(config)
	if err != nil {
		t.Fatalf("The client was not created: %v", err)
	}
	client.newNonce = func() string { return testNonce }
	client.now = func() time.Time { return testNow }

	return client
}
