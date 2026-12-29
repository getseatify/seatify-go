package seatify

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

const maxHostnameLength = 191

// Device is a device that the License API binds to a license.
//
// A device is also a [DeviceIdentity]. Set a device in [LicenseClientConfig] when the application
// already has its own fingerprint.
type Device struct {
	// Fingerprint identifies the device. The License API compares the fingerprint as an exact
	// string, and a different fingerprint is a different device. Use the same value every time. Spaces
	// and line feeds around the fingerprint are ignored. The License API accepts up to 1024 characters.
	Fingerprint string

	// Hostname is the name of the device. The dashboard shows the device by this name. Leave it
	// empty when the device has no useful name. The License API accepts up to 191 characters.
	Hostname string
}

// Device returns the device itself.
func (d Device) Device() (Device, error) {
	return d, nil
}

// DeviceIdentity is a source of the device that the client sends to the License API.
//
// The client uses [SystemDeviceIdentity] when the application sets no identity. Write your own type
// when the application already identifies the device in another way. To use a fixed fingerprint, set
// a [Device].
type DeviceIdentity interface {
	// Device returns the device that the application runs on. Return the same fingerprint every
	// time, because a new fingerprint takes another device slot of the license. The caller of the
	// client method gets an error of Device without a change. Several goroutines can call Device at
	// the same time.
	Device() (Device, error)
}

// SystemDeviceIdentity is the default device identity.
//
// The fingerprint is the SHA-256 of the hardware ID in lower-case hex. The hardware ID never leaves
// the device. Every application that uses a Seatify SDK on one device sends the same fingerprint, so
// the device is the same for all products of a vendor.
//
//   - On macOS, the hardware ID is the hardware UUID of the Mac.
//   - On Windows, it is the MachineGuid of the registry.
//   - On Linux, it is the content of /etc/machine-id.
//
// A container often has no machine ID, or all containers of one image have the same one. Set a
// [Device] with your own fingerprint for an application that runs in a container.
type SystemDeviceIdentity struct {
	// IncludeHostname sends the name of the device as the hostname. The name often contains the
	// name of a person, such as "Anna's MacBook Pro". The dashboard shows the device without a name
	// when the SDK sends no hostname.
	IncludeHostname bool
}

// Device returns the device that the application runs on. It returns [ErrFingerprintUnavailable]
// when the hardware ID cannot be read.
func (i SystemDeviceIdentity) Device() (Device, error) {
	hardwareID, err := readHardwareID()
	if err != nil {
		return Device{}, &FingerprintUnavailableError{Err: err}
	}

	fingerprint, err := hardwareFingerprint(hardwareID)
	if err != nil {
		return Device{}, err
	}

	device := Device{Fingerprint: fingerprint}
	if i.IncludeHostname {
		device.Hostname = trimHostname(readHostname())
	}

	return device, nil
}

func hardwareFingerprint(hardwareID string) (string, error) {
	hardwareID = strings.TrimSuffix(hardwareID, "\n")
	if hardwareID == "" {
		return "", &FingerprintUnavailableError{Err: errors.New("the hardware ID is empty")}
	}

	// A Linux image has this text until its first start. All devices with the text would share one
	// fingerprint.
	if hardwareID == "uninitialized" {
		return "", &FingerprintUnavailableError{Err: errors.New("the machine ID is not initialized")}
	}

	hash := sha256.Sum256([]byte(hardwareID))

	return hex.EncodeToString(hash[:]), nil
}

// The License API refuses a longer hostname, and a long name must not make a claim fail.
func trimHostname(hostname string) string {
	characters := []rune(strings.TrimSpace(hostname))

	return string(characters[:min(len(characters), maxHostnameLength)])
}
