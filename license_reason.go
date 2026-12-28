package seatify

// LicenseReason is the cause of a refused answer. A refused answer is a result and not an error.
//
// The API can get new reasons. A reason that this version of the SDK does not know has the text that
// the API sent.
type LicenseReason string

const (
	// ReasonLicenseNotFound means that no license has this key. Ask the user to check the key.
	ReasonLicenseNotFound LicenseReason = "license_not_found"

	// ReasonProductMismatch means that the license belongs to another product than the publishable
	// key. Ask the user to check the key.
	ReasonProductMismatch LicenseReason = "product_mismatch"

	// ReasonSuspended means that the license is suspended.
	ReasonSuspended LicenseReason = "suspended"

	// ReasonExpired means that the license has expired, and that the policy uses Expire.
	ReasonExpired LicenseReason = "expired"

	// ReasonDeviceRequired means that the policy binds devices, and that the request has no device.
	ReasonDeviceRequired LicenseReason = "device_required"

	// ReasonCustomerRequired means that the policy binds users, and that the claim has no user.
	ReasonCustomerRequired LicenseReason = "customer_required"

	// ReasonDeviceLimitReached means that all device slots of the license are taken. The user must
	// release another device first.
	ReasonDeviceLimitReached LicenseReason = "device_limit_reached"

	// ReasonSeatLimitReached means that all seats of the license are taken.
	ReasonSeatLimitReached LicenseReason = "seat_limit_reached"

	// ReasonNotClaimed means that the device has no binding on this license, or that its heartbeat
	// lease has ended. Claim the license again.
	ReasonNotClaimed LicenseReason = "not_claimed"

	// ReasonHeartbeatNotRequired means that the policy does not require heartbeats. Stop sending
	// them.
	ReasonHeartbeatNotRequired LicenseReason = "heartbeat_not_required"

	// ReasonOfflineValidationNotEnabled means that the policy does not allow offline validation.
	ReasonOfflineValidationNotEnabled LicenseReason = "offline_validation_not_enabled"

	// ReasonProcessTrackingNotEnabled means that the policy does not count concurrent runs.
	ReasonProcessTrackingNotEnabled LicenseReason = "process_tracking_not_enabled"

	// ReasonProcessLimitReached means that all process slots of the device are taken.
	ReasonProcessLimitReached LicenseReason = "process_limit_reached"

	// ReasonProcessNotSpawned means that the device has no running process with this process ID.
	ReasonProcessNotSpawned LicenseReason = "process_not_spawned"

	// ReasonTrialNotEnabled means that the product has no trial, or that new trials are not allowed
	// and the device has no trial.
	ReasonTrialNotEnabled LicenseReason = "trial_not_enabled"

	// ReasonTrialLimitReached means that the vendor has reached the trial limit of its plan, and
	// that the device has no trial.
	ReasonTrialLimitReached LicenseReason = "trial_limit_reached"

	// ReasonReleaseNotAllowed means that the license is a trial license. The device of a trial
	// license cannot be released.
	ReasonReleaseNotAllowed LicenseReason = "release_not_allowed"
)
