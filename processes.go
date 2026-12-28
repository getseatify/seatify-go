package seatify

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"time"
)

// ProcessRequest is the request of [LicenseClient.SpawnProcess], [LicenseClient.ProcessHeartbeat] and
// [LicenseClient.ExitProcess]. LicenseKey is required.
type ProcessRequest struct {
	// LicenseKey is the license key that the device claimed.
	LicenseKey string

	// ProcessID is the ID of this copy of the application on the device. The default is the process
	// ID from the operating system. Send the same ID in the spawn, the process heartbeats and the
	// exit.
	ProcessID string

	// Device is the device that claimed the license. The client uses its DeviceIdentity when Device
	// is nil.
	Device *Device
}

// SpawnProcess registers this copy of the application on the device and starts the lease of the
// process.
//
// Spawn the process each time the application starts, after the device claimed the license. The policy
// must count concurrent runs. The claim shows this in ProcessHeartbeat.Tracked. A spawn with a process
// ID that is already running starts its lease again and does not take another process slot.
//
// The answer has the Process, and it never has entitlements. The spawn answers
// [ReasonProcessLimitReached] when all process slots of the device are taken. A refused spawn is not
// an error.
func (c *LicenseClient) SpawnProcess(ctx context.Context, request ProcessRequest) (LicenseCheck, error) {
	body, err := c.processRequestBody(request)
	if err != nil {
		return LicenseCheck{}, err
	}

	return c.sendLicenseCheck(ctx, "v1/processes/spawn", body)
}

// ProcessHeartbeat starts the lease of the process again.
//
// Send a process heartbeat every ProcessHeartbeat.Interval of the [LicenseCheck] while the application
// runs. When the lease ends, the process heartbeat answers [ReasonProcessNotSpawned]. The application
// must then spawn the process again. A process heartbeat does not start the heartbeat lease of the
// device again.
//
// The answer never has entitlements. A refused process heartbeat is not an error.
func (c *LicenseClient) ProcessHeartbeat(ctx context.Context, request ProcessRequest) (LicenseCheck, error) {
	body, err := c.processRequestBody(request)
	if err != nil {
		return LicenseCheck{}, err
	}

	return c.sendLicenseCheck(ctx, "v1/processes/heartbeat", body)
}

// ProcessExit is the answer of [LicenseClient.ExitProcess].
type ProcessExit struct {
	// Exited is true when Seatify removed the process.
	Exited bool

	// Reason is the cause when Exited is false. It is empty when Exited is true.
	//
	// After [ReasonNotClaimed] or [ReasonProcessNotSpawned], the process holds no process slot. The
	// application does not need to report the exit again.
	Reason LicenseReason

	// SignedAt is the date that the License API signed the answer.
	SignedAt time.Time
}

// ExitProcess removes the process. The process slot is then free for another copy of the application.
//
// Report the exit when the application closes. The exit also works on an expired or suspended license.
// When the application stops without an exit, the slot is free after the lease of the process ends. A
// refused exit is not an error.
func (c *LicenseClient) ExitProcess(ctx context.Context, request ProcessRequest) (ProcessExit, error) {
	body, err := c.processRequestBody(request)
	if err != nil {
		return ProcessExit{}, err
	}

	var answer struct {
		Exited *bool         `json:"exited"`
		Reason LicenseReason `json:"reason"`
	}

	signedAt, err := c.send(ctx, http.MethodPost, "v1/processes/exit", body, &answer)
	if err != nil {
		return ProcessExit{}, err
	}

	if answer.Exited == nil {
		return ProcessExit{}, ErrUnreadableAnswer
	}

	return ProcessExit{Exited: *answer.Exited, Reason: answer.Reason, SignedAt: signedAt}, nil
}

func (c *LicenseClient) processRequestBody(request ProcessRequest) (licenseRequestBody, error) {
	body, err := c.requestBody(request.LicenseKey, request.Device, systemDetails{})
	if err != nil {
		return licenseRequestBody{}, err
	}

	if request.ProcessID == "" {
		request.ProcessID = strconv.Itoa(os.Getpid())
	}
	body.Process = &processBody{PID: request.ProcessID}

	return body, nil
}
