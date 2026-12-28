package seatify

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, content []byte) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "Atlas.dmg")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func signedTestArtifact(content []byte, key ed25519.PrivateKey, keyID string) Artifact {
	hash := sha256.Sum256(content)
	fileHash := hex.EncodeToString(hash[:])

	return Artifact{
		SHA256:       fileHash,
		Signature:    base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte("artifact/"+fileHash))),
		SigningKeyID: keyID,
	}
}

// The content is larger than one part that the SDK reads.
func largeTestContent() []byte {
	content := make([]byte, 3<<20+17)
	for i := range content {
		content[i] = byte(i * 31)
	}

	return content
}

func TestFileOfTheReleaseIsValid(t *testing.T) {
	server := newTestServer("")
	olderKey := newTestKey(2)
	client, err := NewDistributionClient(DistributionClientConfig{
		SigningKeyID: testKeyID,
		SigningKeys: map[string]string{
			testKeyID:          encodedPublicKey(server.key),
			"olderkey00000001": encodedPublicKey(olderKey),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, content := range [][]byte{nil, []byte("small"), largeTestContent()} {
		path := writeTestFile(t, content)
		if err := client.Verify(signedTestArtifact(content, server.key, testKeyID), path); err != nil {
			t.Errorf("A file with %d bytes gives the error %v.", len(content), err)
		}
		if err := client.Verify(signedTestArtifact(content, olderKey, "olderkey00000001"), path); err != nil {
			t.Errorf("The signature of an older key gives the error %v.", err)
		}
	}
}

func TestAnotherFileIsRefused(t *testing.T) {
	server := newTestServer("")
	client := newTestDistributionClient(t, server)
	content := largeTestContent()
	valid := signedTestArtifact(content, server.key, testKeyID)

	changedContent := largeTestContent()
	changedContent[2_000_000] ^= 1

	upperCaseHash := valid
	upperCaseHash.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(server.key, []byte("artifact/"+strings.ToUpper(valid.SHA256))))
	withoutPrefix := valid
	withoutPrefix.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(server.key, []byte(valid.SHA256)))
	notBase64 := valid
	notBase64.Signature = "not Base64"

	for name, test := range map[string]struct {
		artifact Artifact
		content  []byte
	}{
		"a changed file":                       {valid, changedContent},
		"a shortened file":                     {valid, content[:len(content)-1]},
		"a changed file with its own SHA-256":  {Artifact{SHA256: signedTestArtifact(changedContent, server.key, testKeyID).SHA256, Signature: valid.Signature, SigningKeyID: testKeyID}, changedContent},
		"a signature of another key":           {signedTestArtifact(content, newTestKey(2), testKeyID), content},
		"a key ID without an embedded key":     {signedTestArtifact(content, server.key, "unknownkey000001"), content},
		"a signature over the upper-case hash": {upperCaseHash, content},
		"a signature without the prefix":       {withoutPrefix, content},
		"a signature that is not Base64":       {notBase64, content},
		"no signature":                         {Artifact{SHA256: valid.SHA256, SigningKeyID: testKeyID}, content},
	} {
		if err := client.Verify(test.artifact, writeTestFile(t, test.content)); !errors.Is(err, ErrInvalidArtifact) {
			t.Errorf("%s gives the error %v.", name, err)
		}
	}
}

func TestFileThatCannotBeReadKeepsItsError(t *testing.T) {
	server := newTestServer("")
	artifact := signedTestArtifact(nil, server.key, testKeyID)

	err := newTestDistributionClient(t, server).Verify(artifact, filepath.Join(t.TempDir(), "missing"))
	if !errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrInvalidArtifact) {
		t.Errorf("The error is %v.", err)
	}
}
