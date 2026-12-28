package seatify

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type licenseFileVector struct {
	LicenseFile string               `json:"license_file"`
	LicenseKey  string               `json:"license_key"`
	SigningKeys map[string]string    `json:"signing_keys"`
	Algorithm   string               `json:"algorithm"`
	Fingerprint *string              `json:"fingerprint"`
	Expected    licenseFileVectorEnd `json:"expected"`
}

type licenseFileVectorEnd struct {
	Error    *string        `json:"error"`
	Contents map[string]any `json:"contents"`
}

func (v licenseFileVector) request() OpenLicenseFileRequest {
	var identity DeviceIdentity = failingIdentity{err: &FingerprintUnavailableError{Err: errors.New("the test has no fingerprint")}}
	if v.Fingerprint != nil {
		identity = Device{Fingerprint: *v.Fingerprint}
	}

	return OpenLicenseFileRequest{
		LicenseFile:    v.LicenseFile,
		LicenseKey:     v.LicenseKey,
		SigningKeys:    v.SigningKeys,
		Algorithm:      map[string]LicenseFileAlgorithm{"plain": LicenseFilePlain, "encrypted": LicenseFileEncrypted}[v.Algorithm],
		DeviceIdentity: identity,
	}
}

func readLicenseFileVector(t *testing.T, name string) licenseFileVector {
	t.Helper()

	var vector licenseFileVector
	readVector(t, filepath.Join("testdata", "vectors", "license-files", name+".json"), &vector)
	return vector
}

// The contents are written as the JSON of the file again, so the test compares every value with the
// test data and does not use the decoder of the SDK for the expected values.
func contentsJSON(t *testing.T, contents LicenseFileContents) map[string]any {
	t.Helper()

	seconds := func(duration time.Duration) any {
		if duration == 0 {
			return nil
		}
		return duration.Seconds()
	}
	license := map[string]any{
		"id":           contents.License.ID,
		"name":         contents.License.Name,
		"key_hash":     contents.License.KeyHash,
		"expires_at":   contents.License.ExpiresAt,
		"activated_at": contents.License.ActivatedAt,
		"status":       contents.License.Status,
		"expired":      contents.License.Expired,
		"trial":        contents.License.Trial,
	}
	if contents.License.Name == "" {
		license["name"] = nil
	}

	fields := map[string]any{
		"meta": map[string]any{
			"issued": contents.Meta.IssuedAt,
			"expiry": contents.Meta.ExpiresAt,
			"ttl":    seconds(contents.Meta.TTL),
			"scope":  contents.Meta.Scope,
		},
		"license":      license,
		"limits":       contents.Limits,
		"entitlements": contents.Entitlements,
		"heartbeat": map[string]any{
			"required":         contents.Heartbeat.Required,
			"interval_seconds": seconds(contents.Heartbeat.Interval),
			"grace_seconds":    seconds(contents.Heartbeat.Grace),
		},
		"expiration": map[string]any{
			"strategy":             contents.Expiration.Strategy,
			"grace_period_seconds": seconds(contents.Expiration.GracePeriod),
		},
	}
	if processes := contents.ProcessHeartbeat; processes != nil {
		fields["process_heartbeat"] = map[string]any{
			"tracked":          processes.Tracked,
			"interval_seconds": seconds(processes.Interval),
			"grace_seconds":    seconds(processes.Grace),
		}
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func TestSharedLicenseFiles(t *testing.T) {
	knownErrors := map[string]error{
		"invalidLicenseFile":     ErrInvalidLicenseFile,
		"invalidSigningKey":      ErrInvalidSigningKey,
		"fingerprintUnavailable": ErrFingerprintUnavailable,
	}

	for _, path := range vectorPaths(t, "license-files") {
		t.Run(filepath.Base(path), func(t *testing.T) {
			var vector licenseFileVector
			readVector(t, path, &vector)

			contents, err := OpenLicenseFile(vector.request())

			if vector.Expected.Error != nil {
				expected, known := knownErrors[*vector.Expected.Error]
				if !known {
					t.Fatalf("The test does not know the error %s.", *vector.Expected.Error)
				}
				if !errors.Is(err, expected) {
					t.Errorf("The error is %v.", err)
				}
				if !reflect.DeepEqual(contents, LicenseFileContents{}) {
					t.Errorf("The refused file has the contents %+v.", contents)
				}
				return
			}

			if err != nil {
				t.Fatal(err)
			}
			// The worked examples have no field trial, and the SDK must read it as false.
			license := vector.Expected.Contents["license"].(map[string]any)
			if _, found := license["trial"]; !found {
				license["trial"] = false
			}
			if opened := contentsJSON(t, contents); !reflect.DeepEqual(opened, vector.Expected.Contents) {
				t.Errorf("The contents are %v.", opened)
			}
		})
	}
}

func TestErrorOfTheIdentityReachesTheCallerForAFileForTheDevice(t *testing.T) {
	failure := errors.New("the identity failed")
	for _, name := range []string{"plain-device", "encrypted-device"} {
		request := readLicenseFileVector(t, name).request()
		request.DeviceIdentity = failingIdentity{err: failure}

		if _, err := OpenLicenseFile(request); err != failure {
			t.Errorf("The error of %s is %v.", name, err)
		}
	}
}

type countingIdentity struct {
	device Device
	reads  *int
}

func (i countingIdentity) Device() (Device, error) {
	*i.reads++
	return i.device, nil
}

func TestDeviceIsReadOnlyOnceForAFile(t *testing.T) {
	vector := readLicenseFileVector(t, "encrypted-device")
	request := vector.request()
	reads := 0
	request.DeviceIdentity = countingIdentity{device: Device{Fingerprint: *vector.Fingerprint}, reads: &reads}

	if _, err := OpenLicenseFile(request); err != nil {
		t.Fatal(err)
	}
	if reads != 1 {
		t.Errorf("The device was read %d times.", reads)
	}
}

func TestSpaceAroundTheFingerprintIsIgnored(t *testing.T) {
	for _, algorithm := range []LicenseFileAlgorithm{LicenseFilePlain, LicenseFileEncrypted} {
		_, err := OpenLicenseFile(OpenLicenseFileRequest{
			LicenseFile:    testLicenseFile{fingerprint: "device-1", algorithm: algorithm}.build(),
			LicenseKey:     testLicenseKey,
			SigningKeys:    map[string]string{testFileKeyID: encodedPublicKey(newTestKey(2))},
			Algorithm:      algorithm,
			DeviceIdentity: Device{Fingerprint: " device-1\n"},
		})
		if err != nil {
			t.Errorf("The error of the algorithm %s is %v.", algorithm, err)
		}
	}
}

func TestMissingAlgorithmIsAnErrorOfTheApplication(t *testing.T) {
	request := readLicenseFileVector(t, "plain-license").request()
	request.Algorithm = ""

	if _, err := OpenLicenseFile(request); err == nil || errors.Is(err, ErrInvalidLicenseFile) {
		t.Errorf("The error is %v.", err)
	}
}

func signedLicenseFile(t *testing.T, encoded string, algorithm LicenseFileAlgorithm) OpenLicenseFileRequest {
	t.Helper()

	key := newTestKey(1)
	envelope, err := json.Marshal(map[string]string{
		"enc": encoded,
		"sig": base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte("license/"+encoded))),
		"alg": string(algorithm),
		"kid": testKeyID,
	})
	if err != nil {
		t.Fatal(err)
	}

	return OpenLicenseFileRequest{
		LicenseFile:    "-----BEGIN SEATIFY LICENSE FILE-----\n" + base64.StdEncoding.EncodeToString(envelope) + "\n-----END SEATIFY LICENSE FILE-----",
		LicenseKey:     "ATLAS-7AB34-BAMJ7-SB9H4-QXJTT",
		SigningKeys:    map[string]string{testKeyID: encodedPublicKey(key)},
		Algorithm:      algorithm,
		DeviceIdentity: testDevice,
	}
}

func TestSignedFileWithADamagedCiphertextIsRefused(t *testing.T) {
	encode := base64.StdEncoding.EncodeToString
	ciphertext, iv, tag := make([]byte, 32), make([]byte, 12), make([]byte, 16)

	for name, encoded := range map[string]string{
		"two parts":        encode(ciphertext) + "." + encode(iv),
		"four parts":       encode(ciphertext) + "." + encode(iv) + "." + encode(tag) + "." + encode(tag),
		"part not Base64":  encode(ciphertext) + ".*." + encode(tag),
		"empty nonce":      encode(ciphertext) + ".." + encode(tag),
		"short nonce":      encode(ciphertext) + "." + encode(iv[:8]) + "." + encode(tag),
		"long nonce":       encode(ciphertext) + "." + encode(make([]byte, 16)) + "." + encode(tag),
		"empty ciphertext": "." + encode(iv) + ".",
		"wrong tag":        encode(ciphertext) + "." + encode(iv) + "." + encode(tag),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := OpenLicenseFile(signedLicenseFile(t, encoded, LicenseFileEncrypted)); !errors.Is(err, ErrInvalidLicenseFile) {
				t.Errorf("The error is %v.", err)
			}
		})
	}
}

const licenseFileContentsBody = `{"meta":{"issued":"2027-01-15T08:00:00Z","expiry":"2027-02-14T08:00:00Z","ttl":2592000,"scope":null},"license":{"id":"lic0000000000001","name":null,"key_hash":"6b6ef46aa586aa8f158ed4aa31df41227eca1570ca2289ed91aec5d9062075f7","expires_at":null,"activated_at":null,"status":"active","expired":false,"trial":false},"limits":{"max_devices":null,"max_seats":null,"max_processes":null},"entitlements":[{"code":"PRO","name":"Pro"}],"heartbeat":{"required":false,"interval_seconds":null,"grace_seconds":null},"expiration":{"strategy":"a_new_rule","grace_period_seconds":null}}`

func TestSignedFileWithoutARequiredFieldIsRefused(t *testing.T) {
	encode := func(body string) string { return base64.StdEncoding.EncodeToString([]byte(body)) }

	contents, err := OpenLicenseFile(signedLicenseFile(t, encode(licenseFileContentsBody), LicenseFilePlain))
	if err != nil {
		t.Fatal(err)
	}
	if contents.Expiration.Strategy != "a_new_rule" {
		t.Errorf("The new rule is %q.", contents.Expiration.Strategy)
	}

	for _, field := range []string{
		`"issued":"2027-01-15T08:00:00Z",`,
		`"expiry":"2027-02-14T08:00:00Z",`,
		`"ttl":2592000,`,
		`"id":"lic0000000000001",`,
		`"key_hash":"6b6ef46aa586aa8f158ed4aa31df41227eca1570ca2289ed91aec5d9062075f7",`,
		`"status":"active",`,
		`"expired":false,`,
		`"limits":{"max_devices":null,"max_seats":null,"max_processes":null},`,
		`"entitlements":[{"code":"PRO","name":"Pro"}],`,
		`"code":"PRO",`,
		`"required":false,`,
		`"strategy":"a_new_rule",`,
	} {
		t.Run(field, func(t *testing.T) {
			body := strings.Replace(licenseFileContentsBody, field, "", 1)
			if body == licenseFileContentsBody {
				t.Fatal("The body did not change.")
			}
			if _, err := OpenLicenseFile(signedLicenseFile(t, encode(body), LicenseFilePlain)); !errors.Is(err, ErrInvalidLicenseFile) {
				t.Errorf("The error is %v.", err)
			}
		})
	}
}
