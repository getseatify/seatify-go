package seatify

import (
	"context"
	"net/http"
	"time"
)

// ClaimRequest is the request of [LicenseClient.Claim]. LicenseKey is required.
type ClaimRequest struct {
	// LicenseKey is the license key that the user entered.
	LicenseKey string

	// User is the person who uses the license. The claim answers [ReasonCustomerRequired] when the
	// policy binds users and User is nil.
	User *LicenseUser

	// Device is the device to bind. The client uses its DeviceIdentity when Device is nil.
	Device *Device
}

// Claim claims the license for the user and the device.
//
// The policy of the license defines what the claim binds. A claim can take a seat for the user, bind
// the device, or both. The License API ignores a user or a device that the policy does not bind, so
// the application can send both in every claim.
//
// Decide on Valid of the answer. A refused claim is not an error.
func (c *LicenseClient) Claim(ctx context.Context, request ClaimRequest) (LicenseCheck, error) {
	body, err := c.requestBody(request.LicenseKey, request.Device, c.systemDetails())
	if err != nil {
		return LicenseCheck{}, err
	}
	body.User = request.User

	return c.sendLicenseCheck(ctx, "v1/licenses/claim", body)
}

// ValidateRequest is the request of [LicenseClient.Validate]. LicenseKey is required.
type ValidateRequest struct {
	// LicenseKey is the license key that the device claimed.
	LicenseKey string

	// Device is the device to check. The client uses its DeviceIdentity when Device is nil.
	Device *Device
}

// Validate checks that the license can be used on the device.
//
// Validate the license on each start. When the policy binds devices, the device must claim the
// license first. A validation does not start the heartbeat lease again.
//
// Decide on Valid of the answer. A refused validation is not an error.
func (c *LicenseClient) Validate(ctx context.Context, request ValidateRequest) (LicenseCheck, error) {
	body, err := c.requestBody(request.LicenseKey, request.Device, c.systemDetails())
	if err != nil {
		return LicenseCheck{}, err
	}

	return c.sendLicenseCheck(ctx, "v1/licenses/validate", body)
}

// HeartbeatRequest is the request of [LicenseClient.Heartbeat]. LicenseKey is required.
type HeartbeatRequest struct {
	// LicenseKey is the license key that the device claimed.
	LicenseKey string

	// Device is the device that claimed the license. The client uses its DeviceIdentity when Device
	// is nil.
	Device *Device
}

// Heartbeat starts the heartbeat lease of the device again.
//
// Send a heartbeat every Heartbeat.Interval of the [LicenseCheck] while the application runs. When
// the lease ends, Seatify releases the device, and the heartbeat answers [ReasonNotClaimed]. The
// application must then claim the license again.
//
// The answer never has entitlements. A refused heartbeat is not an error.
func (c *LicenseClient) Heartbeat(ctx context.Context, request HeartbeatRequest) (LicenseCheck, error) {
	body, err := c.requestBody(request.LicenseKey, request.Device, c.systemDetails())
	if err != nil {
		return LicenseCheck{}, err
	}

	return c.sendLicenseCheck(ctx, "v1/licenses/heartbeat", body)
}

// ReleaseRequest is the request of [LicenseClient.Release]. LicenseKey is required.
type ReleaseRequest struct {
	// LicenseKey is the license key that the device claimed.
	LicenseKey string

	// Device is the device to release. The client uses its DeviceIdentity when Device is nil.
	Device *Device
}

// LicenseRelease is the answer of [LicenseClient.Release].
type LicenseRelease struct {
	// Released is true when Seatify removed the binding of the device.
	Released bool

	// Reason is the cause when Released is false. It is empty when Released is true.
	//
	// After [ReasonNotClaimed], the device holds no device slot. The application can remove the
	// stored license key, as after a successful release.
	Reason LicenseReason

	// SignedAt is the date that the License API signed the answer.
	SignedAt time.Time
}

// Release removes the binding of the device from the license. The device slot is then free for
// another device.
//
// Release the license when the user signs out or moves the license to another device. The release also
// works on an expired or suspended license. The seat of the user stays. The release of a trial license
// answers [ReasonReleaseNotAllowed]. A refused release is not an error.
func (c *LicenseClient) Release(ctx context.Context, request ReleaseRequest) (LicenseRelease, error) {
	body, err := c.requestBody(request.LicenseKey, request.Device, systemDetails{})
	if err != nil {
		return LicenseRelease{}, err
	}

	var answer struct {
		Released *bool         `json:"released"`
		Reason   LicenseReason `json:"reason"`
	}

	signedAt, err := c.send(ctx, http.MethodPost, "v1/licenses/release", body, &answer)
	if err != nil {
		return LicenseRelease{}, err
	}

	if answer.Released == nil {
		return LicenseRelease{}, ErrUnreadableAnswer
	}

	return LicenseRelease{Released: *answer.Released, Reason: answer.Reason, SignedAt: signedAt}, nil
}

// StartTrialRequest is the request of [LicenseClient.StartTrial]. Every field is optional.
type StartTrialRequest struct {
	// User is the person who starts the trial. Seatify stores the user on the trial license when the
	// trial is created. A trial takes no seat.
	User *LicenseUser

	// Device is the device of the trial. The client uses its DeviceIdentity when Device is nil.
	Device *Device
}

// TrialStart is the answer of [LicenseClient.StartTrial].
//
// A running trial has a valid Check and a LicenseKey. An ended or a suspended trial also has its
// license key, and Check has the reason. Store the license key in both cases. The vendor can extend
// or reinstate the trial, and a later validation then shows the trial again.
type TrialStart struct {
	// LicenseKey is the license key of the trial license. It is empty when the device has no trial
	// and the start was refused.
	LicenseKey string

	// Check is the license check of the trial license. Decide on its Valid.
	Check LicenseCheck
}

// StartTrial starts a trial of the product on the device, or returns the trial that the device
// already started.
//
// The product needs a trial, which the vendor sets up in the Seatify dashboard. Seatify creates a
// trial license, claims the license for the device and answers with the license key. Each device gets
// one trial of the product. A second start on the same device returns the same license key and the
// same expiry date, also after the application is installed again. Store the license key, and validate
// it as any other license.
//
// The start answers [ReasonTrialNotEnabled] when the product has no trial or does not allow new
// trials, and [ReasonTrialLimitReached] when the vendor has reached the trial limit of its plan. An
// ended trial answers [ReasonExpired]. A refused start is not an error.
func (c *LicenseClient) StartTrial(ctx context.Context, request StartTrialRequest) (TrialStart, error) {
	body, err := c.requestBody("", request.Device, c.systemDetails())
	if err != nil {
		return TrialStart{}, err
	}
	body.User = request.User

	var answer struct {
		licenseCheckBody
		Key string `json:"key"`
	}

	signedAt, err := c.send(ctx, http.MethodPost, "v1/licenses/start-trial", body, &answer)
	if err != nil {
		return TrialStart{}, err
	}

	check, err := answer.check(signedAt)
	if err != nil {
		return TrialStart{}, err
	}

	// An application that stores no key cannot validate the trial later.
	if check.Valid && answer.Key == "" {
		return TrialStart{}, ErrUnreadableAnswer
	}

	return TrialStart{LicenseKey: answer.Key, Check: check}, nil
}

func (c *LicenseClient) sendLicenseCheck(ctx context.Context, path string, body licenseRequestBody) (LicenseCheck, error) {
	var answer licenseCheckBody

	signedAt, err := c.send(ctx, http.MethodPost, path, body, &answer)
	if err != nil {
		return LicenseCheck{}, err
	}

	return answer.check(signedAt)
}
