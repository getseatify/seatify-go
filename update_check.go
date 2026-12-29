package seatify

import "time"

// UpdateRequest is the request of [DistributionClient.CheckForUpdate]. Version is required.
type UpdateRequest struct {
	// Version is the semantic version that the application runs, such as "1.1.0" or "1.2.0-beta.1",
	// without the prefix "v".
	Version string

	// LicenseKey is the license key of the user. A licensed product requires a key. Leave it empty
	// for an open product.
	LicenseKey string

	// Device is the device that the application claims the license with. The activity of the license
	// then shows the device when the device has an active binding on the license. The device never
	// changes the answer.
	//
	// The client does not read the device itself. It sends only the fingerprint, and it sends the
	// fingerprint only with a license key. A fingerprint with characters other than printable ASCII
	// is not sent.
	Device *Device

	// Channel is the channel that the check uses. The check covers this channel and every more stable
	// channel. The default is the channel of Version.
	Channel ReleaseChannel

	// Constraint is a major version, such as "2", or a major and minor version, such as "2.1". The
	// check then offers only versions on this line.
	Constraint string

	// Platform is the platform of the file. The default is the platform of the running build.
	Platform Platform

	// Arch is the architecture of the file. The default is the architecture of the running build. An
	// Intel build that runs on Apple silicon therefore gets a file for Intel.
	Arch Architecture

	// AnyPlatform matches files of every platform and architecture. The client then ignores Platform
	// and Arch. Use it for a file that has no platform.
	AnyPlatform bool

	// Filetype is the type of the file, such as "dmg" or "tar.gz". Use it when a release has several
	// files for one platform and architecture.
	Filetype string
}

// UpdateCheck is the answer of [DistributionClient.CheckForUpdate].
//
// Decide on Valid first. When Valid is true and Update is nil, the application runs the newest
// version.
type UpdateCheck struct {
	// Valid is false when the license is refused. It is true when there is no update.
	Valid bool

	// Reason is the cause when Valid is false: [ReasonProductMismatch], [ReasonSuspended] or
	// [ReasonExpired]. It is empty when Valid is true.
	Reason LicenseReason

	// Current is the version that the check sent.
	Current string

	// Update is the release to install. It is nil when no release has a higher version, or when Valid
	// is false.
	Update *Update

	// SignedAt is the date that the Distribution API signed the answer.
	SignedAt time.Time
}

// Update is the release that an [UpdateCheck] offers.
type Update struct {
	ID string `json:"id"`

	// Version is the version to install.
	Version string `json:"version"`

	// Channel is the channel of the release.
	Channel ReleaseChannel `json:"channel"`

	// Name is the name of the release. It is empty when the release has no name.
	Name string `json:"name"`

	// Notes are the release notes. They are empty when the release has none. The application can show
	// them to the user.
	Notes string `json:"notes"`

	// PublishedAt is the time when the release was first published.
	PublishedAt time.Time `json:"published_at"`

	// Artifacts are the files of the release whose upload has finished.
	Artifacts []Artifact `json:"artifacts"`

	// Artifact is the file for the platform, the architecture and the file type of the check. It is
	// nil when no single file matches. Then choose a file from Artifacts.
	Artifact *Artifact `json:"artifact"`
}

func (u Update) isComplete() bool {
	if u.ID == "" || u.Version == "" || u.PublishedAt.IsZero() || u.Artifact != nil && !u.Artifact.isComplete() {
		return false
	}
	for _, artifact := range u.Artifacts {
		if !artifact.isComplete() {
			return false
		}
	}

	return true
}

// ReleaseChannel is the channel of a release.
//
// An update check covers its channel and every more stable channel. The channel [ChannelDev] contains
// only dev releases. A channel that is not in this version of the SDK has the text that the API sent.
type ReleaseChannel string

const (
	// ChannelStable has the releases without a pre-release part, such as 2.1.0.
	ChannelStable ReleaseChannel = "stable"

	// ChannelRC has the release candidates, such as 2.1.0-rc.1.
	ChannelRC ReleaseChannel = "rc"

	// ChannelBeta has the beta releases, such as 2.1.0-beta.1.
	ChannelBeta ReleaseChannel = "beta"

	// ChannelAlpha has the alpha releases, such as 2.1.0-alpha.1.
	ChannelAlpha ReleaseChannel = "alpha"

	// ChannelDev has every other pre-release, such as 2.1.0-nightly.5.
	ChannelDev ReleaseChannel = "dev"
)
