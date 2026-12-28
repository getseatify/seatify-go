package seatify

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"
	"time"
)

const signedHeaders = "(request-target) host date digest seatify-nonce"

type responseVerifier struct {
	publicKeys   map[string]ed25519.PublicKey
	maxClockSkew time.Duration
}

func newResponseVerifier(signingKeys map[string]string, maxClockSkew time.Duration) (responseVerifier, error) {
	publicKeys := make(map[string]ed25519.PublicKey, len(signingKeys))
	for keyID, encodedKey := range signingKeys {
		publicKey, err := base64.StdEncoding.DecodeString(encodedKey)
		if err != nil || len(publicKey) != ed25519.PublicKeySize {
			return responseVerifier{}, &InvalidSigningKeyError{KeyID: keyID}
		}
		publicKeys[keyID] = publicKey
	}

	return responseVerifier{publicKeys: publicKeys, maxClockSkew: maxClockSkew}, nil
}

// The signing string is built from the request that was sent and from the received bytes. Only the
// date is taken from the answer.
func (v responseVerifier) verify(req *http.Request, nonce string, header http.Header, body []byte, now time.Time) (time.Time, error) {
	bodyHash := sha256.Sum256(body)
	digest := "sha-256=" + base64.StdEncoding.EncodeToString(bodyHash[:])
	if header.Get("Digest") != digest {
		return time.Time{}, ErrInvalidSignature
	}

	parameters, valid := parseSignatureParameters(header.Get("Seatify-Signature"))
	if !valid || parameters["algorithm"] != "ed25519" || parameters["headers"] != signedHeaders {
		return time.Time{}, ErrInvalidSignature
	}

	publicKey, found := v.publicKeys[parameters["keyid"]]
	if !found {
		return time.Time{}, ErrInvalidSignature
	}

	signature, err := base64.StdEncoding.DecodeString(parameters["signature"])
	if err != nil {
		return time.Time{}, ErrInvalidSignature
	}

	date := header.Get("Date")
	signedAt, err := time.Parse(http.TimeFormat, date)
	if err != nil {
		return time.Time{}, ErrInvalidSignature
	}

	signingString := strings.Join([]string{
		"(request-target): " + strings.ToLower(req.Method) + " " + req.URL.RequestURI(),
		"host: " + req.URL.Host,
		"date: " + date,
		"digest: " + digest,
		"seatify-nonce: " + nonce,
	}, "\n")

	if !ed25519.Verify(publicKey, []byte(signingString), signature) {
		return time.Time{}, ErrInvalidSignature
	}

	if v.maxClockSkew > 0 && signedAt.Sub(now).Abs() > v.maxClockSkew {
		return time.Time{}, &ClockMismatchError{SignedAt: signedAt}
	}

	return signedAt, nil
}

func parseSignatureParameters(header string) (map[string]string, bool) {
	parameters := map[string]string{}
	for parameter := range strings.SplitSeq(header, ",") {
		name, value, found := strings.Cut(strings.TrimSpace(parameter), "=")
		if !found || len(value) < 2 || value[0] != '"' || value[len(value)-1] != '"' {
			return nil, false
		}
		parameters[name] = value[1 : len(value)-1]
	}

	return parameters, true
}
