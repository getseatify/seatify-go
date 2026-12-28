package seatify

import "time"

// A license file is refused when the clock of the device is earlier than a known time by more than
// this. The clock of a device is often a few seconds behind the clock of Seatify.
const maxLicenseFileClockSkew = 5 * time.Minute

// LicenseFileContents are the contents of a license file that passed the checks of [OpenLicenseFile].
//
// The contents hold the license as it was at check-out. Call Check to work out the status of the
// license at the current time. Then use the entitlements and the limits as the application uses them
// from a validation.
type LicenseFileContents struct {
	// Meta has the lifetime and the scope of the file.
	Meta LicenseFileMeta

	// License is the license as it was at check-out.
	License LicenseFileLicense

	// Limits are the limits of the license.
	Limits Limits

	// Entitlements are the entitlements of the license.
	Entitlements []Entitlement

	// Heartbeat has the heartbeat settings of the policy.
	Heartbeat HeartbeatSettings

	// ProcessHeartbeat has the process settings of the policy. It is nil in a file from an older License
	// API, which does not write these settings.
	ProcessHeartbeat *ProcessHeartbeatSettings

	// Expiration has the After expiry rule and the grace period of the policy.
	Expiration LicenseFileExpiration
}

// LicenseFileMeta has the lifetime and the scope of a license file.
type LicenseFileMeta struct {
	// IssuedAt is the time when Seatify issued the file.
	IssuedAt time.Time

	// ExpiresAt is the time when the file expires. This is not the expiry date of the license.
	ExpiresAt time.Time

	// TTL is the lifetime of the file.
	TTL time.Duration

	// Scope is the device of the file. It is nil when the file is valid on every device of the
	// license.
	Scope *LicenseFileScope
}

// LicenseFileScope is the device that a file for one device is valid on.
type LicenseFileScope struct {
	// FingerprintHash is the SHA-256 of the fingerprint of the device in lower-case hex.
	FingerprintHash string `json:"fingerprint_hash"`
}

// LicenseFileLicense is the license as it was at check-out. The file never contains the license key.
type LicenseFileLicense struct {
	ID string

	// Name is empty when the license has no name.
	Name string

	// KeyHash is the SHA-256 of the license key in lower-case hex.
	KeyHash string

	// ExpiresAt is nil when the license has no expiry date.
	ExpiresAt *time.Time

	// ActivatedAt is the time of the first claim. It is nil when the license was never claimed.
	ActivatedAt *time.Time

	// Status is the status at check-out. [LicenseFileContents.Check] returns the status at the
	// current time.
	Status LicenseStatus

	// Expired is true when the license had expired at check-out.
	Expired bool

	// Trial is true when the license is a trial license.
	Trial bool
}

// LicenseFileExpiration has the rules that decide what happens after the expiry date of the license.
type LicenseFileExpiration struct {
	// Strategy is the After expiry rule of the policy.
	Strategy ExpirationStrategy

	// GracePeriod is the time after the expiry date in which the license is still valid. It is zero
	// when the policy has no grace period.
	GracePeriod time.Duration
}

// ExpirationStrategy is the After expiry rule of a policy. The rule decides whether an expired license
// can still be used.
//
// The API can get new rules. A rule that this version of the SDK does not know has the text that the
// API sent, and the SDK handles it like [StrategyExpire].
type ExpirationStrategy string

const (
	// StrategyExpire means that an expired license cannot be used.
	StrategyExpire ExpirationStrategy = "expire"

	// StrategyKeepAccess means that an expired license can still be used.
	StrategyKeepAccess ExpirationStrategy = "keep_access"

	// StrategyPerpetualFallback means that an expired license can still be used. The license keeps
	// the releases that came out before it expired.
	StrategyPerpetualFallback ExpirationStrategy = "perpetual_fallback"
)

// LicenseFileCheckRequest is the request of [LicenseFileContents.Check].
type LicenseFileCheckRequest struct {
	// LatestSeenAt is the latest time that the application has seen. Leave it zero when the
	// application has stored no time yet.
	LatestSeenAt time.Time

	// Now is the time of the clock of the device. The default is [time.Now].
	Now time.Time
}

// LicenseFileCheck is the status of a license that [LicenseFileContents.Check] worked out from a
// license file.
type LicenseFileCheck struct {
	// Valid is true when the application can use the license.
	Valid bool

	// Status is the status of the license at the time of the check. The status is [StatusActive],
	// [StatusGrace] or [StatusExpired], because Seatify issues no file for a suspended license.
	Status LicenseStatus

	// Expired is true when the expiry date and the grace period have passed. An expired license is
	// still valid when the policy uses Keep access or Perpetual fallback.
	Expired bool

	// Reason is [ReasonExpired] when Valid is false. It is empty when Valid is true.
	Reason LicenseReason

	// LatestSeenAt is the latest time that the application has seen. Store it, and pass it to the
	// next check.
	LatestSeenAt time.Time
}

// Check works out the status of the license at the current time.
//
// Store LatestSeenAt of the answer after each check, and pass it to the next check. A clock that is set
// back then cannot make an old file valid again. Also store the SignedAt date of each online answer when
// it is later. The clock of the device can be up to five minutes behind.
//
// Decide on Valid of the answer. An expired license under the Expire rule is not an error. The method
// returns [ErrLicenseFileExpired] when the file has expired, and [ErrClockMovedBack] when the clock of
// the device is too early.
func (c LicenseFileContents) Check(request LicenseFileCheckRequest) (LicenseFileCheck, error) {
	if request.Now.IsZero() {
		request.Now = time.Now()
	}

	// Go compares two times of one process with the monotonic clock, which does not show that the
	// clock of the device was set back. Round removes the monotonic clock.
	now := request.Now.Round(0)
	earliest := c.Meta.IssuedAt
	if latestSeenAt := request.LatestSeenAt.Round(0); latestSeenAt.After(earliest) {
		earliest = latestSeenAt
	}

	if now.Add(maxLicenseFileClockSkew).Before(earliest) {
		return LicenseFileCheck{}, &ClockMovedBackError{LatestSeenAt: earliest}
	}
	if now.Before(earliest) {
		now = earliest
	}

	if now.After(c.Meta.ExpiresAt) {
		return LicenseFileCheck{}, &LicenseFileExpiredError{ExpiresAt: c.Meta.ExpiresAt}
	}

	check := LicenseFileCheck{Valid: true, Status: StatusActive, LatestSeenAt: now}
	if c.License.ExpiresAt == nil || now.Before(*c.License.ExpiresAt) {
		return check, nil
	}
	if now.Before(c.License.ExpiresAt.Add(c.Expiration.GracePeriod)) {
		check.Status = StatusGrace

		return check, nil
	}

	check.Status = StatusExpired
	check.Expired = true
	if c.Expiration.Strategy != StrategyKeepAccess && c.Expiration.Strategy != StrategyPerpetualFallback {
		check.Valid = false
		check.Reason = ReasonExpired
	}

	return check, nil
}

type licenseFileBody struct {
	Meta struct {
		Issued *time.Time        `json:"issued"`
		Expiry *time.Time        `json:"expiry"`
		TTL    *int64            `json:"ttl"`
		Scope  *LicenseFileScope `json:"scope"`
	} `json:"meta"`
	License struct {
		ID          string        `json:"id"`
		Name        string        `json:"name"`
		KeyHash     string        `json:"key_hash"`
		ExpiresAt   *time.Time    `json:"expires_at"`
		ActivatedAt *time.Time    `json:"activated_at"`
		Status      LicenseStatus `json:"status"`
		Expired     *bool         `json:"expired"`
		Trial       bool          `json:"trial"`
	} `json:"license"`
	Limits       *Limits       `json:"limits"`
	Entitlements []Entitlement `json:"entitlements"`
	Heartbeat    struct {
		Required        *bool `json:"required"`
		IntervalSeconds int64 `json:"interval_seconds"`
		GraceSeconds    int64 `json:"grace_seconds"`
	} `json:"heartbeat"`
	ProcessHeartbeat *struct {
		Tracked         *bool `json:"tracked"`
		IntervalSeconds int64 `json:"interval_seconds"`
		GraceSeconds    int64 `json:"grace_seconds"`
	} `json:"process_heartbeat"`
	Expiration struct {
		Strategy           ExpirationStrategy `json:"strategy"`
		GracePeriodSeconds int64              `json:"grace_period_seconds"`
	} `json:"expiration"`
}

func (b licenseFileBody) isComplete() bool {
	if b.Meta.Issued == nil || b.Meta.Expiry == nil || b.Meta.TTL == nil {
		return false
	}
	if b.License.ID == "" || b.License.KeyHash == "" || b.License.Status == "" || b.License.Expired == nil {
		return false
	}
	if b.Limits == nil || b.Entitlements == nil || b.Heartbeat.Required == nil || b.Expiration.Strategy == "" {
		return false
	}
	if b.ProcessHeartbeat != nil && b.ProcessHeartbeat.Tracked == nil {
		return false
	}

	for _, entitlement := range b.Entitlements {
		if entitlement.Code == "" {
			return false
		}
	}

	return true
}

func (b licenseFileBody) contents() LicenseFileContents {
	contents := LicenseFileContents{
		Meta: LicenseFileMeta{
			IssuedAt:  *b.Meta.Issued,
			ExpiresAt: *b.Meta.Expiry,
			TTL:       time.Duration(*b.Meta.TTL) * time.Second,
			Scope:     b.Meta.Scope,
		},
		License: LicenseFileLicense{
			ID:          b.License.ID,
			Name:        b.License.Name,
			KeyHash:     b.License.KeyHash,
			ExpiresAt:   b.License.ExpiresAt,
			ActivatedAt: b.License.ActivatedAt,
			Status:      b.License.Status,
			Expired:     *b.License.Expired,
			Trial:       b.License.Trial,
		},
		Limits:       *b.Limits,
		Entitlements: b.Entitlements,
		Heartbeat: HeartbeatSettings{
			Required: *b.Heartbeat.Required,
			Interval: time.Duration(b.Heartbeat.IntervalSeconds) * time.Second,
			Grace:    time.Duration(b.Heartbeat.GraceSeconds) * time.Second,
		},
		Expiration: LicenseFileExpiration{
			Strategy:    b.Expiration.Strategy,
			GracePeriod: time.Duration(b.Expiration.GracePeriodSeconds) * time.Second,
		},
	}
	if b.ProcessHeartbeat != nil {
		contents.ProcessHeartbeat = &ProcessHeartbeatSettings{
			Tracked:  *b.ProcessHeartbeat.Tracked,
			Interval: time.Duration(b.ProcessHeartbeat.IntervalSeconds) * time.Second,
			Grace:    time.Duration(b.ProcessHeartbeat.GraceSeconds) * time.Second,
		}
	}

	return contents
}
