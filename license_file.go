package seatify

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

// LicenseFileAlgorithm is the algorithm of the license files of a policy.
//
// The policy sets the algorithm of the license files. Use the same algorithm in the application. A
// file that names another algorithm is not valid, because the algorithm must never come from the
// file.
type LicenseFileAlgorithm string

const (
	// LicenseFileEncrypted means that the policy encrypts license files.
	LicenseFileEncrypted LicenseFileAlgorithm = "aes-256-gcm+ed25519"

	// LicenseFilePlain means that the policy does not encrypt license files.
	LicenseFilePlain LicenseFileAlgorithm = "base64+ed25519"
)

// OpenLicenseFileRequest is the request of [OpenLicenseFile]. Every field except DeviceIdentity is
// required.
type OpenLicenseFileRequest struct {
	// LicenseFile is the license file as the check-out returned it.
	LicenseFile string

	// LicenseKey is the license key that the application stored. Spaces around the key and its case
	// are ignored.
	LicenseKey string

	// SigningKeys are the embedded public keys. Each key ID maps to an Ed25519 public key in Base64.
	SigningKeys map[string]string

	// Algorithm is the algorithm of the license files of the policy.
	Algorithm LicenseFileAlgorithm

	// DeviceIdentity is the source of the fingerprint of this device. The default is
	// [SystemDeviceIdentity]. Use the same identity as in [LicenseClientConfig].
	DeviceIdentity DeviceIdentity
}

// OpenLicenseFile verifies a license file and returns its contents. The file comes from
// [LicenseClient.CheckOut] or from the Seatify dashboard. Opening a file needs no network and no
// [LicenseClient].
//
// The function checks the signature of the file with the embedded key that the file names. It decrypts
// an encrypted file, and it checks that the file is for this license key. A file for one device must
// also be for this device. The function reads the device only for such a file.
//
// Call [LicenseFileContents.Check] before the application uses the contents, because an expired file
// also opens.
//
// The function returns [ErrInvalidLicenseFile] when a check fails, [ErrInvalidSigningKey] when an
// embedded key is not a Base64 Ed25519 public key, or the error of the device identity.
func OpenLicenseFile(request OpenLicenseFileRequest) (LicenseFileContents, error) {
	// This is an error of the application. ErrInvalidLicenseFile would make the application delete a
	// good file.
	if request.Algorithm != LicenseFileEncrypted && request.Algorithm != LicenseFilePlain {
		return LicenseFileContents{}, fmt.Errorf("seatify: the license file algorithm %q is not valid", request.Algorithm)
	}
	if request.DeviceIdentity == nil {
		request.DeviceIdentity = SystemDeviceIdentity{}
	}
	licenseKey := strings.ToUpper(strings.TrimSpace(request.LicenseKey))

	publicKeys := make(map[string]ed25519.PublicKey, len(request.SigningKeys))
	for keyID, encodedKey := range request.SigningKeys {
		publicKey, err := base64.StdEncoding.DecodeString(encodedKey)
		if err != nil || len(publicKey) != ed25519.PublicKeySize {
			return LicenseFileContents{}, &InvalidSigningKeyError{KeyID: keyID}
		}
		publicKeys[keyID] = publicKey
	}

	envelope, err := readLicenseFileEnvelope(request.LicenseFile)
	if err != nil {
		return LicenseFileContents{}, err
	}
	if envelope.Algorithm != request.Algorithm {
		return LicenseFileContents{}, ErrInvalidLicenseFile
	}

	publicKey, found := publicKeys[envelope.KeyID]
	if !found {
		return LicenseFileContents{}, ErrInvalidLicenseFile
	}
	signature, err := base64.StdEncoding.DecodeString(envelope.Signature)
	if err != nil || !ed25519.Verify(publicKey, []byte("license/"+envelope.Encoded), signature) {
		return LicenseFileContents{}, ErrInvalidLicenseFile
	}

	fingerprintHash := sync.OnceValues(func() (string, error) {
		device, err := request.DeviceIdentity.Device()
		if err != nil {
			return "", err
		}
		// The License API ignores spaces around a fingerprint before it hashes the fingerprint.
		hash := sha256.Sum256([]byte(strings.TrimSpace(device.Fingerprint)))

		return hex.EncodeToString(hash[:]), nil
	})

	var content []byte
	var openedForDevice bool
	if request.Algorithm == LicenseFileEncrypted {
		content, openedForDevice, err = decryptLicenseFile(envelope.Encoded, licenseKey, fingerprintHash)
		if err != nil {
			return LicenseFileContents{}, err
		}
	} else {
		content, err = base64.StdEncoding.DecodeString(envelope.Encoded)
		if err != nil {
			return LicenseFileContents{}, ErrInvalidLicenseFile
		}
	}

	var body licenseFileBody
	if err := json.Unmarshal(content, &body); err != nil || !body.isComplete() {
		return LicenseFileContents{}, ErrInvalidLicenseFile
	}

	keyHash := sha256.Sum256([]byte(licenseKey))
	if body.License.KeyHash != hex.EncodeToString(keyHash[:]) {
		return LicenseFileContents{}, ErrInvalidLicenseFile
	}

	if scope := body.Meta.Scope; scope != nil {
		hash, err := fingerprintHash()
		if err != nil {
			return LicenseFileContents{}, err
		}
		if scope.FingerprintHash != hash {
			return LicenseFileContents{}, ErrInvalidLicenseFile
		}
	} else if openedForDevice {
		return LicenseFileContents{}, ErrInvalidLicenseFile
	}

	return body.contents(), nil
}

type licenseFileEnvelope struct {
	Encoded   string               `json:"enc"`
	Signature string               `json:"sig"`
	Algorithm LicenseFileAlgorithm `json:"alg"`
	KeyID     string               `json:"kid"`
}

func readLicenseFileEnvelope(licenseFile string) (licenseFileEnvelope, error) {
	var encoded strings.Builder
	for line := range strings.Lines(licenseFile) {
		if line = strings.TrimSpace(line); !strings.HasPrefix(line, "-----") {
			encoded.WriteString(line)
		}
	}

	decoded, err := base64.StdEncoding.DecodeString(encoded.String())
	if err != nil {
		return licenseFileEnvelope{}, ErrInvalidLicenseFile
	}

	var envelope licenseFileEnvelope
	if err := json.Unmarshal(decoded, &envelope); err != nil {
		return licenseFileEnvelope{}, ErrInvalidLicenseFile
	}

	return envelope, nil
}

// The scope of the file is inside the ciphertext, so the key of a file for the whole license is tried
// first. AES-GCM refuses a wrong key, and the device is read only for a file for one device.
func decryptLicenseFile(encoded, licenseKey string, fingerprintHash func() (string, error)) (content []byte, openedForDevice bool, err error) {
	parts := strings.Split(encoded, ".")
	if len(parts) != 3 {
		return nil, false, ErrInvalidLicenseFile
	}

	ciphertext, ciphertextErr := base64.StdEncoding.DecodeString(parts[0])
	iv, ivErr := base64.StdEncoding.DecodeString(parts[1])
	tag, tagErr := base64.StdEncoding.DecodeString(parts[2])
	if ciphertextErr != nil || ivErr != nil || tagErr != nil {
		return nil, false, ErrInvalidLicenseFile
	}
	sealed := append(ciphertext, tag...)

	if content, err := openAESGCM(licenseKey, iv, sealed); err == nil {
		return content, false, nil
	}

	hash, err := fingerprintHash()
	if err != nil {
		return nil, false, err
	}
	content, err = openAESGCM(licenseKey+hash, iv, sealed)
	if err != nil {
		return nil, false, ErrInvalidLicenseFile
	}

	return content, true, nil
}

func openAESGCM(keyMaterial string, iv, sealed []byte) ([]byte, error) {
	key := sha256.Sum256([]byte(keyMaterial))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	// Open panics when the nonce has another length.
	if len(iv) != gcm.NonceSize() {
		return nil, ErrInvalidLicenseFile
	}

	return gcm.Open(nil, iv, sealed, nil)
}
