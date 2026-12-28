package seatify

import "runtime"

// Artifact is a file of a release.
//
// Download the file from URL. Check the downloaded file with [DistributionClient.Verify] before the
// application installs it.
type Artifact struct {
	ID string `json:"id"`

	// Filename is the name of the file.
	Filename string `json:"filename"`

	// Filetype is the file type from the extension of the filename, such as "dmg" or "tar.gz". It is
	// empty when the filename has no extension.
	Filetype string `json:"filetype"`

	// Platform is the platform of the file. It is empty when the file has no platform.
	Platform Platform `json:"platform"`

	// Arch is the architecture of the file. It is empty when the file has no architecture.
	Arch Architecture `json:"arch"`

	// ContentType is the content type of the file.
	ContentType string `json:"content_type"`

	// Size is the size of the file in bytes.
	Size int64 `json:"size"`

	// SHA256 is the SHA-256 of the file in lower-case hex.
	SHA256 string `json:"sha256"`

	// Signature is the Ed25519 signature of the file in Base64.
	Signature string `json:"signature"`

	// SigningKeyID is the ID of the signing key that made Signature.
	SigningKeyID string `json:"signing_key_id"`

	// VendorSignature is the signature for an update framework, such as a Sparkle signature. It is
	// empty when the file has none. Seatify does not check this signature.
	VendorSignature string `json:"vendor_signature"`

	// URL is the download address of the file. The Distribution API answers it with a redirect to a
	// signed link. For a licensed product, send the license key in the header Seatify-License-Key. To
	// show the device in the activity of the license, also send its fingerprint in the header
	// Seatify-Device-Fingerprint.
	URL string `json:"url"`
}

func (a Artifact) isComplete() bool {
	return a.ID != "" && a.Filename != "" && a.SHA256 != "" && a.Signature != "" && a.SigningKeyID != "" && a.URL != ""
}

// Platform is the platform of an [Artifact]. A platform that this version of the SDK does not know has
// the text that the API sent.
type Platform string

const (
	PlatformDarwin  Platform = "darwin"
	PlatformWindows Platform = "windows"
	PlatformLinux   Platform = "linux"
	PlatformIOS     Platform = "ios"
	PlatformAndroid Platform = "android"
	PlatformFreeBSD Platform = "freebsd"
)

const buildPlatform = Platform(runtime.GOOS)

// Architecture is the architecture of an [Artifact]. An architecture that this version of the SDK does
// not know has the text that the API sent.
type Architecture string

const (
	ArchAMD64 Architecture = "amd64"
	ArchARM64 Architecture = "arm64"
	ArchX86   Architecture = "x86"
	ArchARM   Architecture = "arm"

	// ArchUniversal is a build that runs on more than one architecture, such as a universal macOS
	// application.
	ArchUniversal Architecture = "universal"
)

func buildArchitecture() Architecture {
	if runtime.GOARCH == "386" {
		return ArchX86
	}

	return Architecture(runtime.GOARCH)
}
