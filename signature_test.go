package seatify

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestChangedAnswerIsRefused(t *testing.T) {
	tests := []struct {
		name          string
		changeSigning func(*signing)
		changeAnswer  func(*signedAnswer)
	}{
		{name: "changed body", changeAnswer: func(a *signedAnswer) { a.body = `{"product":{"id":"x","name":"x","code":"x"}}` }},
		{name: "changed body with a new digest", changeSigning: func(s *signing) { s.body = "{}" }, changeAnswer: func(a *signedAnswer) { a.body = pingBody }},
		{name: "missing digest", changeAnswer: func(a *signedAnswer) { a.header.Del("Digest") }},
		{name: "missing signature", changeAnswer: func(a *signedAnswer) { a.header.Del("Seatify-Signature") }},
		{name: "missing date", changeAnswer: func(a *signedAnswer) { a.header.Del("Date") }},
		{name: "date that is not an HTTP date", changeAnswer: func(a *signedAnswer) { a.header.Set("Date", "2027-01-15T08:00:00Z") }},
		{name: "changed date", changeAnswer: func(a *signedAnswer) { a.header.Set("Date", "Fri, 15 Jan 2027 08:00:01 GMT") }},
		{name: "another nonce", changeSigning: func(s *signing) { s.nonce = "other-nonce" }},
		{name: "no nonce", changeSigning: func(s *signing) { s.nonce = "" }},
		{name: "another path", changeSigning: func(s *signing) { s.target = "/v1/licenses/validate" }},
		{name: "another method", changeSigning: func(s *signing) { s.method = "POST" }},
		{name: "another host", changeSigning: func(s *signing) { s.host = "license.seatify.dev" }},
		{name: "unknown key ID", changeSigning: func(s *signing) { s.keyID = "otherkey00000001" }},
		{name: "another key under the same key ID", changeSigning: func(s *signing) { s.key = newTestKey(2) }},
		{name: "another algorithm", changeSigning: func(s *signing) { s.algorithm = "rsa-sha256" }},
		{name: "other signed headers", changeSigning: func(s *signing) { s.headers = "(request-target) host date digest" }},
		{name: "parameter without quotes", changeAnswer: func(a *signedAnswer) {
			a.header.Set("Seatify-Signature", strings.Replace(a.header.Get("Seatify-Signature"), `algorithm="ed25519"`, "algorithm=ed25519", 1))
		}},
		{name: "signature that is not Base64", changeAnswer: func(a *signedAnswer) {
			a.header.Set("Seatify-Signature", strings.Replace(a.header.Get("Seatify-Signature"), ` signature="`, ` signature="not base64 `, 1))
		}},
		{name: "old date and changed body", changeSigning: func(s *signing) { s.date = testNow.Add(-time.Hour) }, changeAnswer: func(a *signedAnswer) { a.body = "{}" }},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer(pingBody)
			server.changeSigning = test.changeSigning
			server.changeAnswer = test.changeAnswer

			ping, err := newTestClient(t, server.config()).Ping(t.Context())

			if !errors.Is(err, ErrInvalidSignature) {
				t.Errorf("The error is %v.", err)
			}
			if ping != (Ping{}) {
				t.Errorf("The refused answer returned %+v.", ping)
			}
		})
	}
}

func TestOldKeyInTheMapStillVerifies(t *testing.T) {
	oldKey := newTestKey(2)
	server := newTestServer(pingBody)
	server.changeSigning = func(s *signing) {
		s.key = oldKey
		s.keyID = "oldkey0000000001"
	}
	config := server.config()
	config.SigningKeys["oldkey0000000001"] = encodedPublicKey(oldKey)

	if _, err := newTestClient(t, config).Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestClockSkew(t *testing.T) {
	tests := []struct {
		name         string
		maxClockSkew time.Duration
		offset       time.Duration
		mismatch     bool
	}{
		{name: "too early", maxClockSkew: 5 * time.Minute, offset: -301 * time.Second, mismatch: true},
		{name: "too late", maxClockSkew: 5 * time.Minute, offset: 301 * time.Second, mismatch: true},
		{name: "earliest accepted date", maxClockSkew: 5 * time.Minute, offset: -300 * time.Second},
		{name: "latest accepted date", maxClockSkew: 5 * time.Minute, offset: 300 * time.Second},
		{name: "no limit", offset: -365 * 24 * time.Hour},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			signedAt := testNow.Add(test.offset)
			server := newTestServer(pingBody)
			server.changeSigning = func(s *signing) { s.date = signedAt }
			config := server.config()
			config.MaxClockSkew = test.maxClockSkew

			ping, err := newTestClient(t, config).Ping(t.Context())

			if !test.mismatch {
				if err != nil {
					t.Fatal(err)
				}
				if !ping.SignedAt.Equal(signedAt) {
					t.Errorf("The signed date is %v.", ping.SignedAt)
				}
				return
			}

			var mismatch *ClockMismatchError
			if !errors.Is(err, ErrClockMismatch) || !errors.As(err, &mismatch) {
				t.Fatalf("The error is %v.", err)
			}
			if !mismatch.SignedAt.Equal(signedAt) {
				t.Errorf("The signed date is %v.", mismatch.SignedAt)
			}
		})
	}
}

func TestSignatureHeaderWithOtherSpacingVerifies(t *testing.T) {
	for _, separator := range []string{",", " , ", ",  ", ",\t"} {
		server := newTestServer(pingBody)
		server.changeAnswer = func(a *signedAnswer) {
			a.header.Set("Seatify-Signature", " "+strings.ReplaceAll(a.header.Get("Seatify-Signature"), `", `, `"`+separator)+" ")
		}

		if _, err := newTestClient(t, server.config()).Ping(t.Context()); err != nil {
			t.Errorf("The separator %q gives the error %v.", separator, err)
		}
	}
}
