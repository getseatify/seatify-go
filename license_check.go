package seatify

import "time"

// LicenseCheck is the answer of a claim, a validation, a heartbeat, a spawn or a process heartbeat.
//
// Decide on Valid. A refused answer has a Reason. When no license has the key, the answer has only
// the reason. Every other refused answer also has the status, the license, the limits and the
// heartbeat settings, so the application can show the status of a suspended or expired license.
type LicenseCheck struct {
	// Valid is true when the application can use the license.
	Valid bool

	// Status is the state of the license. It is empty when no license has the key. Do not decide on
	// the status, because an expired license can still be valid.
	Status LicenseStatus

	// Expired is true when the expiry date and the grace period have passed. An expired license is
	// still valid when the policy uses Keep access or Perpetual fallback.
	Expired bool

	// Reason is the cause when Valid is false. It is empty when Valid is true.
	Reason LicenseReason

	// License is nil when no license has the key.
	License *License

	// Entitlements are the entitlements of the license. They are empty in a refused answer and in
	// the answer to a heartbeat, a spawn or a process heartbeat. Take the entitlements from a claim
	// or a validation.
	Entitlements []Entitlement

	// Limits are the limits of the license.
	Limits Limits

	// Device is the binding of the device. It is nil when the policy does not bind devices, and in
	// most refused answers.
	Device *DeviceBinding

	// Heartbeat has the heartbeat settings of the policy.
	Heartbeat HeartbeatSettings

	// Process is the process of a spawn or a process heartbeat. It is nil in every other answer.
	Process *ProcessBinding

	// ProcessHeartbeat has the process settings of the policy.
	ProcessHeartbeat ProcessHeartbeatSettings

	// SignedAt is the date that the License API signed the answer. You can store it as the latest
	// time that the application has seen.
	SignedAt time.Time
}

// LicenseStatus is the state of a license.
//
// The API can get new statuses. A status that this version of the SDK does not know has the text
// that the API sent.
type LicenseStatus string

const (
	// StatusActive means that the license can be used, and that its expiry date has not passed.
	StatusActive LicenseStatus = "active"

	// StatusGrace means that the expiry date has passed, but that the grace period has not ended.
	StatusGrace LicenseStatus = "grace"

	// StatusExpired means that the expiry date and the grace period have passed.
	StatusExpired LicenseStatus = "expired"

	// StatusSuspended means that the vendor suspended the license.
	StatusSuspended LicenseStatus = "suspended"
)

// License is a license as the License API shows it. It never contains the license key.
type License struct {
	ID string `json:"id"`

	// Name is empty when the license has no name.
	Name string `json:"name"`

	// ExpiresAt is nil when the license has no expiry date.
	ExpiresAt *time.Time `json:"expires_at"`

	// ActivatedAt is the time of the first claim. It is nil when the license was never claimed.
	ActivatedAt *time.Time `json:"activated_at"`

	// Trial is true when the license is a trial license. Only [LicenseClient.StartTrial] creates a
	// trial license.
	Trial bool `json:"trial"`
}

// Entitlement is an entitlement of a license.
type Entitlement struct {
	// Code is the code of the entitlement. Check this value in the application.
	Code string `json:"code"`

	// Name is the name of the entitlement.
	Name string `json:"name"`
}

// Limits are the limits of a license, with the overrides of the license applied. A nil value means
// that there is no limit.
type Limits struct {
	MaxDevices *int `json:"max_devices"`
	MaxSeats   *int `json:"max_seats"`

	// MaxProcesses is the limit on concurrent runs on each device.
	MaxProcesses *int `json:"max_processes"`
}

// DeviceBinding is the binding of the device to the license.
type DeviceBinding struct {
	ID string `json:"id"`

	// ExpiresAt is the end of the heartbeat lease. It is nil when the policy does not require
	// heartbeats. This is not the expiry date of the license.
	ExpiresAt *time.Time `json:"expires_at"`
}

// ProcessBinding is a copy of the application that runs under the license on the device.
type ProcessBinding struct {
	ID string `json:"id"`

	// ProcessID is the process ID that the application sent.
	ProcessID string `json:"pid"`

	// ExpiresAt is the end of the process lease. This is not the expiry date of the license.
	ExpiresAt time.Time `json:"expires_at"`
}

// HeartbeatSettings are the heartbeat settings of a policy.
type HeartbeatSettings struct {
	// Required is true when the policy requires heartbeats.
	Required bool

	// Interval is the time between two heartbeats. It is zero when heartbeats are not required.
	Interval time.Duration

	// Grace is the extra time that the lease lasts after the interval. It is zero when the policy
	// has no heartbeat grace.
	Grace time.Duration
}

// ProcessHeartbeatSettings are the process settings of a policy.
type ProcessHeartbeatSettings struct {
	// Tracked is true when Seatify counts the concurrent runs of the application.
	Tracked bool

	// Interval is the time between two process heartbeats. It is zero when Tracked is false.
	Interval time.Duration

	// Grace is the extra time that the process lease lasts after the interval. It is zero when the
	// policy has no process grace.
	Grace time.Duration
}

// A field is a pointer when the decoder must show that the answer does not have it.
type licenseCheckBody struct {
	Valid        *bool          `json:"valid"`
	Status       LicenseStatus  `json:"status"`
	Expired      *bool          `json:"expired"`
	Reason       LicenseReason  `json:"reason"`
	License      *License       `json:"license"`
	Entitlements []Entitlement  `json:"entitlements"`
	Limits       Limits         `json:"limits"`
	Device       *DeviceBinding `json:"device"`
	Heartbeat    *struct {
		Required        *bool `json:"required"`
		IntervalSeconds int64 `json:"interval_seconds"`
		GraceSeconds    int64 `json:"grace_seconds"`
	} `json:"heartbeat"`
	Process          *ProcessBinding `json:"process"`
	ProcessHeartbeat *struct {
		Tracked         *bool `json:"tracked"`
		IntervalSeconds int64 `json:"interval_seconds"`
		GraceSeconds    int64 `json:"grace_seconds"`
	} `json:"process_heartbeat"`
}

func (b licenseCheckBody) isComplete() bool {
	if b.Valid == nil || b.Expired == nil || b.Entitlements == nil {
		return false
	}
	if b.License != nil && b.License.ID == "" || b.Device != nil && b.Device.ID == "" {
		return false
	}
	if b.Heartbeat != nil && b.Heartbeat.Required == nil {
		return false
	}
	if b.Process != nil && (b.Process.ID == "" || b.Process.ProcessID == "" || b.Process.ExpiresAt.IsZero()) {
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

func (b licenseCheckBody) check(signedAt time.Time) (LicenseCheck, error) {
	if !b.isComplete() {
		return LicenseCheck{}, ErrUnreadableAnswer
	}

	check := LicenseCheck{
		Valid:        *b.Valid,
		Status:       b.Status,
		Expired:      *b.Expired,
		Reason:       b.Reason,
		License:      b.License,
		Entitlements: b.Entitlements,
		Limits:       b.Limits,
		Device:       b.Device,
		Process:      b.Process,
		SignedAt:     signedAt,
	}
	if b.Heartbeat != nil {
		check.Heartbeat = HeartbeatSettings{
			Required: *b.Heartbeat.Required,
			Interval: time.Duration(b.Heartbeat.IntervalSeconds) * time.Second,
			Grace:    time.Duration(b.Heartbeat.GraceSeconds) * time.Second,
		}
	}
	if b.ProcessHeartbeat != nil {
		check.ProcessHeartbeat = ProcessHeartbeatSettings{
			Tracked:  *b.ProcessHeartbeat.Tracked,
			Interval: time.Duration(b.ProcessHeartbeat.IntervalSeconds) * time.Second,
			Grace:    time.Duration(b.ProcessHeartbeat.GraceSeconds) * time.Second,
		}
	}

	return check, nil
}
