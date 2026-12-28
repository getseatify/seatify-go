package seatify

import (
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestSharedFingerprints(t *testing.T) {
	for _, path := range vectorPaths(t, "fingerprints") {
		t.Run(filepath.Base(path), func(t *testing.T) {
			var vector struct {
				HardwareID string `json:"hardware_id"`
				Expected   struct {
					Error       *string `json:"error"`
					Fingerprint string  `json:"fingerprint"`
				} `json:"expected"`
			}
			readVector(t, path, &vector)

			fingerprint, err := hardwareFingerprint(vector.HardwareID)

			if fingerprint != vector.Expected.Fingerprint {
				t.Errorf("The fingerprint is %q.", fingerprint)
			}
			if vector.Expected.Error == nil {
				if err != nil {
					t.Error(err)
				}
				return
			}
			if *vector.Expected.Error != "fingerprintUnavailable" {
				t.Fatalf("The test does not know the error %s.", *vector.Expected.Error)
			}
			var unavailable *FingerprintUnavailableError
			if !errors.Is(err, ErrFingerprintUnavailable) || !errors.As(err, &unavailable) {
				t.Errorf("The error is %v.", err)
			}
		})
	}
}

func TestDeviceIsItsOwnIdentity(t *testing.T) {
	if device, err := testDevice.Device(); err != nil || device != testDevice {
		t.Errorf("The device is %+v with the error %v.", device, err)
	}
}

func TestHostnameIsTrimmedAndCut(t *testing.T) {
	for hostname, expected := range map[string]string{
		"studio-mac\n":           "studio-mac",
		"  \n":                   "",
		"":                       "",
		strings.Repeat("é", 200): strings.Repeat("é", 191),
	} {
		if trimmed := trimHostname(hostname); trimmed != expected {
			t.Errorf("The hostname %q becomes %q.", hostname, trimmed)
		}
	}
}

// A container has no hardware ID, so the test accepts both results.
func TestSystemDeviceHasAStableFingerprintAndNoHostname(t *testing.T) {
	first, err := SystemDeviceIdentity{}.Device()
	if err != nil {
		if !errors.Is(err, ErrFingerprintUnavailable) {
			t.Fatalf("The error is %v.", err)
		}
		t.Skipf("This device has no hardware ID: %v", err)
	}
	second, err := SystemDeviceIdentity{}.Device()

	if err != nil || first != second || first.Hostname != "" || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(first.Fingerprint) {
		t.Errorf("The devices are %+v and %+v with the error %v.", first, second, err)
	}
}

func TestSystemDeviceHasAHostnameWhenTheApplicationAsks(t *testing.T) {
	device, err := SystemDeviceIdentity{IncludeHostname: true}.Device()
	if err != nil {
		t.Skipf("This device has no hardware ID: %v", err)
	}

	if device.Hostname == "" || device.Hostname != trimHostname(readHostname()) {
		t.Errorf("The hostname is %q.", device.Hostname)
	}
}
