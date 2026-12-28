package seatify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	validBody = `{"valid":true,"status":"active","expired":false,"reason":null,"license":{"id":"lic00000000000001","name":"CIRRUS Team Floating Devices #0007","expires_at":"2026-12-20T00:00:00Z","activated_at":"2026-01-22T01:50:56Z"},"entitlements":[{"code":"API_ACCESS","name":"API Access"},{"code":"EXPORT_4K","name":"4K Export"}],"limits":{"max_devices":50,"max_seats":null,"max_processes":4},"device":{"id":"dev00000000000001","expires_at":"2026-09-26T13:44:45.123456789Z"},"heartbeat":{"required":true,"interval_seconds":3600,"grace_seconds":1800},"process":null,"process_heartbeat":{"tracked":true,"interval_seconds":300,"grace_seconds":null}}`

	licenseNotFoundBody = `{"valid":false,"status":null,"expired":false,"reason":"license_not_found","license":null,"entitlements":[],"limits":null,"device":null,"heartbeat":null,"process":null,"process_heartbeat":null}`

	suspendedBody = `{"valid":false,"status":"suspended","expired":false,"reason":"suspended","license":{"id":"lic00000000000001","name":null,"expires_at":null,"activated_at":null},"entitlements":[],"limits":{"max_devices":null,"max_seats":null,"max_processes":null},"device":null,"heartbeat":{"required":false,"interval_seconds":null,"grace_seconds":null},"process":null,"process_heartbeat":{"tracked":false,"interval_seconds":null,"grace_seconds":null}}`

	trialStartedBody = `{"valid":true,"status":"active","expired":false,"reason":null,"license":{"id":"lic00000000000001","name":null,"expires_at":"2027-01-29T08:00:00Z","activated_at":"2027-01-15T08:00:00Z","trial":true},"entitlements":[{"code":"EXPORT_4K","name":"4K Export"}],"limits":{"max_devices":1,"max_seats":null,"max_processes":null},"device":{"id":"dev00000000000001","expires_at":null},"heartbeat":{"required":false,"interval_seconds":null,"grace_seconds":null},"process":null,"process_heartbeat":{"tracked":false,"interval_seconds":null,"grace_seconds":null},"key":"TRIAL-7AB34-BAMJ7-SB9H4-QXJTT"}`

	trialRefusedBody = `{"valid":false,"status":null,"expired":false,"reason":"trial_not_enabled","license":null,"entitlements":[],"limits":null,"device":null,"heartbeat":null,"process":null,"process_heartbeat":null,"key":null}`

	spawnedBody = `{"valid":true,"status":"active","expired":false,"reason":null,"license":{"id":"lic00000000000001","name":"CIRRUS Team Floating Devices #0007","expires_at":"2026-12-20T00:00:00Z","activated_at":"2026-01-22T01:50:56Z"},"entitlements":[],"limits":{"max_devices":50,"max_seats":25,"max_processes":4},"device":{"id":"dev00000000000001","expires_at":"2026-09-26T14:50:43Z"},"heartbeat":{"required":true,"interval_seconds":3600,"grace_seconds":1800},"process":{"id":"prc00000000000001","pid":"4242","expires_at":"2026-09-26T13:27:43.5Z"},"process_heartbeat":{"tracked":true,"interval_seconds":300,"grace_seconds":120}}`

	processLimitReachedBody = `{"valid":false,"status":"active","expired":false,"reason":"process_limit_reached","license":{"id":"lic00000000000001","name":"CIRRUS Team Floating Devices #0007","expires_at":"2026-12-20T00:00:00Z","activated_at":"2026-01-22T01:50:56Z"},"entitlements":[],"limits":{"max_devices":50,"max_seats":25,"max_processes":4},"device":{"id":"dev00000000000001","expires_at":"2026-09-26T14:50:43Z"},"heartbeat":{"required":true,"interval_seconds":3600,"grace_seconds":1800},"process":null,"process_heartbeat":{"tracked":true,"interval_seconds":300,"grace_seconds":120}}`

	releasedBody = `{"released":true,"reason":null}`
	exitedBody   = `{"exited":true,"reason":null}`

	checkedOutBody = `{"valid":true,"reason":null,"certificate":"-----BEGIN SEATIFY LICENSE FILE-----","issued":"2027-01-15T08:00:00Z","expires_at":"2027-02-14T08:00:00Z","ttl":2592000}`
)

type endpoint struct {
	name          string
	path          string
	answer        string
	storesDetails bool
	hasKey        bool
	hasProcess    bool
	call          func(ctx context.Context, client *LicenseClient, device *Device) error
}

var endpoints = []endpoint{
	{
		name: "claim", path: "/v1/licenses/claim", answer: validBody, storesDetails: true, hasKey: true,
		call: func(ctx context.Context, client *LicenseClient, device *Device) error {
			_, err := client.Claim(ctx, ClaimRequest{LicenseKey: "ATLAS-KEY", Device: device})
			return err
		},
	},
	{
		name: "validate", path: "/v1/licenses/validate", answer: validBody, storesDetails: true, hasKey: true,
		call: func(ctx context.Context, client *LicenseClient, device *Device) error {
			_, err := client.Validate(ctx, ValidateRequest{LicenseKey: "ATLAS-KEY", Device: device})
			return err
		},
	},
	{
		name: "heartbeat", path: "/v1/licenses/heartbeat", answer: validBody, storesDetails: true, hasKey: true,
		call: func(ctx context.Context, client *LicenseClient, device *Device) error {
			_, err := client.Heartbeat(ctx, HeartbeatRequest{LicenseKey: "ATLAS-KEY", Device: device})
			return err
		},
	},
	{
		name: "release", path: "/v1/licenses/release", answer: releasedBody, hasKey: true,
		call: func(ctx context.Context, client *LicenseClient, device *Device) error {
			_, err := client.Release(ctx, ReleaseRequest{LicenseKey: "ATLAS-KEY", Device: device})
			return err
		},
	},
	{
		name: "check out", path: "/v1/licenses/check-out", answer: checkedOutBody, storesDetails: true, hasKey: true,
		call: func(ctx context.Context, client *LicenseClient, device *Device) error {
			_, err := client.CheckOut(ctx, CheckOutRequest{LicenseKey: "ATLAS-KEY", Device: device})
			return err
		},
	},
	{
		name: "start trial", path: "/v1/licenses/start-trial", answer: trialStartedBody, storesDetails: true,
		call: func(ctx context.Context, client *LicenseClient, device *Device) error {
			_, err := client.StartTrial(ctx, StartTrialRequest{Device: device})
			return err
		},
	},
	{
		name: "spawn", path: "/v1/processes/spawn", answer: spawnedBody, hasKey: true, hasProcess: true,
		call: func(ctx context.Context, client *LicenseClient, device *Device) error {
			_, err := client.SpawnProcess(ctx, ProcessRequest{LicenseKey: "ATLAS-KEY", Device: device})
			return err
		},
	},
	{
		name: "process heartbeat", path: "/v1/processes/heartbeat", answer: spawnedBody, hasKey: true, hasProcess: true,
		call: func(ctx context.Context, client *LicenseClient, device *Device) error {
			_, err := client.ProcessHeartbeat(ctx, ProcessRequest{LicenseKey: "ATLAS-KEY", Device: device})
			return err
		},
	},
	{
		name: "exit", path: "/v1/processes/exit", answer: exitedBody, hasKey: true, hasProcess: true,
		call: func(ctx context.Context, client *LicenseClient, device *Device) error {
			_, err := client.ExitProcess(ctx, ProcessRequest{LicenseKey: "ATLAS-KEY", Device: device})
			return err
		},
	},
}

func (e endpoint) expectedBody(device map[string]any) map[string]any {
	body := map[string]any{"device": device}
	if e.hasKey {
		body["key"] = "ATLAS-KEY"
	}
	if e.hasProcess {
		body["process"] = map[string]any{"pid": strconv.Itoa(os.Getpid())}
	}
	return body
}

func sentBody(t *testing.T, req *http.Request) map[string]any {
	t.Helper()

	reader, err := req.GetBody()
	if err != nil {
		t.Fatal(err)
	}
	content, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(content, &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func TestEndpointPostsTheKeyAndTheDeviceOfTheIdentity(t *testing.T) {
	for _, endpoint := range endpoints {
		t.Run(endpoint.name, func(t *testing.T) {
			server := newTestServer(endpoint.answer)
			if err := endpoint.call(t.Context(), newTestClient(t, server.config()), nil); err != nil {
				t.Fatal(err)
			}

			req := server.requests[0]
			if req.Method != http.MethodPost || req.URL.String() != testBaseURL+endpoint.path {
				t.Errorf("The request is %s %s.", req.Method, req.URL)
			}
			if req.Header.Get("Content-Type") != "application/json" || req.Header.Get("Seatify-Publishable-Key") != "sfy_pk_test" {
				t.Errorf("The headers are %v.", req.Header)
			}
			expected := endpoint.expectedBody(map[string]any{"fingerprint": "test-fingerprint", "hostname": "test-mac"})
			if body := sentBody(t, req); !reflect.DeepEqual(body, expected) {
				t.Errorf("The body is %v.", body)
			}
		})
	}
}

func TestDeviceOfTheRequestIsSentInsteadOfTheIdentity(t *testing.T) {
	for _, endpoint := range endpoints {
		t.Run(endpoint.name, func(t *testing.T) {
			server := newTestServer(endpoint.answer)
			if err := endpoint.call(t.Context(), newTestClient(t, server.config()), &Device{Fingerprint: "other"}); err != nil {
				t.Fatal(err)
			}

			expected := endpoint.expectedBody(map[string]any{"fingerprint": "other"})
			if body := sentBody(t, server.requests[0]); !reflect.DeepEqual(body, expected) {
				t.Errorf("The body is %v.", body)
			}
		})
	}
}

type failingIdentity struct{ err error }

func (i failingIdentity) Device() (Device, error) { return Device{}, i.err }

func TestErrorOfTheIdentityReachesTheCallerAndNoRequestIsSent(t *testing.T) {
	failure := errors.New("the identity failed")
	for _, endpoint := range endpoints {
		t.Run(endpoint.name, func(t *testing.T) {
			server := newTestServer(endpoint.answer)
			config := server.config()
			config.DeviceIdentity = failingIdentity{err: failure}

			if err := endpoint.call(t.Context(), newTestClient(t, config), nil); err != failure {
				t.Errorf("The error is %v.", err)
			}
			if len(server.requests) != 0 {
				t.Errorf("The client sent %d requests.", len(server.requests))
			}
		})
	}
}

func TestAnswerOfAnotherPathIsRefused(t *testing.T) {
	for _, endpoint := range endpoints {
		t.Run(endpoint.name, func(t *testing.T) {
			server := newTestServer(endpoint.answer)
			server.changeSigning = func(values *signing) { values.target = "/v1/licenses/other" }

			if err := endpoint.call(t.Context(), newTestClient(t, server.config()), nil); !errors.Is(err, ErrInvalidSignature) {
				t.Errorf("The error is %v.", err)
			}
		})
	}
}

func TestAnswerWithoutItsRequiredFieldsIsUnreadable(t *testing.T) {
	for _, endpoint := range endpoints {
		t.Run(endpoint.name, func(t *testing.T) {
			if err := endpoint.call(t.Context(), newTestClient(t, newTestServer(`{}`).config()), nil); !errors.Is(err, ErrUnreadableAnswer) {
				t.Errorf("The error is %v.", err)
			}
		})
	}

	for name, change := range map[string][2]string{
		"valid":                {`"valid":true,`, ``},
		"expired":              {`"expired":false,`, ``},
		"license ID":           {`"id":"lic00000000000001",`, ``},
		"entitlement code":     {`"code":"API_ACCESS",`, ``},
		"device ID":            {`"id":"dev00000000000001",`, ``},
		"heartbeat required":   {`"required":true,`, ``},
		"process tracked":      {`"tracked":true,`, ``},
		"date is not RFC 3339": {`2026-12-20T00:00:00Z`, `20 December 2026`},
	} {
		t.Run(name, func(t *testing.T) {
			body := strings.Replace(validBody, change[0], change[1], 1)
			if body == validBody {
				t.Fatal("The body did not change.")
			}

			_, err := newTestClient(t, newTestServer(body).config()).Validate(t.Context(), ValidateRequest{LicenseKey: "ATLAS-KEY"})
			if !errors.Is(err, ErrUnreadableAnswer) {
				t.Errorf("The error is %v.", err)
			}
		})
	}
}

func TestEndpointSendsTheChosenDetails(t *testing.T) {
	details := systemDetails{
		platform: "darwin", platformVersion: "15.2", arch: "arm64", model: "Mac15,3",
		appVersion: "2.4.1", appBuild: "812", locale: "de-DE",
	}
	for _, endpoint := range endpoints {
		t.Run(endpoint.name, func(t *testing.T) {
			server := newTestServer(endpoint.answer)
			client := newTestClient(t, server.config())
			client.systemDetails = func() systemDetails { return details }
			if err := endpoint.call(t.Context(), client, nil); err != nil {
				t.Fatal(err)
			}

			device := map[string]any{"fingerprint": "test-fingerprint", "hostname": "test-mac"}
			expected := endpoint.expectedBody(device)
			if endpoint.storesDetails {
				device["platform"] = "darwin"
				device["platform_version"] = "15.2"
				device["arch"] = "arm64"
				device["model"] = "Mac15,3"
				expected["app"] = map[string]any{"version": "2.4.1", "build": "812", "locale": "de-DE"}
			}
			if body := sentBody(t, server.requests[0]); !reflect.DeepEqual(body, expected) {
				t.Errorf("The body is %v.", body)
			}
		})
	}
}

func TestLicenseKeyIsTrimmedAndChangedToUpperCase(t *testing.T) {
	server := newTestServer(validBody)
	if _, err := newTestClient(t, server.config()).Claim(t.Context(), ClaimRequest{LicenseKey: " atlas-key\n"}); err != nil {
		t.Fatal(err)
	}

	if key := sentBody(t, server.requests[0])["key"]; key != "ATLAS-KEY" {
		t.Errorf("The key is %q.", key)
	}
}

func TestUserIsSentWithTheFieldsThatAreSet(t *testing.T) {
	expected := map[string]any{"external_ref": "user-42", "email": "ada@example.com", "last_name": "Lovelace"}
	user := &LicenseUser{ExternalRef: "user-42", Email: "ada@example.com", LastName: "Lovelace"}

	server := newTestServer(validBody)
	if _, err := newTestClient(t, server.config()).Claim(t.Context(), ClaimRequest{LicenseKey: "ATLAS-KEY", User: user}); err != nil {
		t.Fatal(err)
	}
	if sent := sentBody(t, server.requests[0])["user"]; !reflect.DeepEqual(sent, expected) {
		t.Errorf("The user of the claim is %v.", sent)
	}

	server = newTestServer(trialStartedBody)
	if _, err := newTestClient(t, server.config()).StartTrial(t.Context(), StartTrialRequest{User: user}); err != nil {
		t.Fatal(err)
	}
	if sent := sentBody(t, server.requests[0])["user"]; !reflect.DeepEqual(sent, expected) {
		t.Errorf("The user of the trial is %v.", sent)
	}
}

func TestProcessIDOfTheRequestIsSent(t *testing.T) {
	server := newTestServer(spawnedBody)
	if _, err := newTestClient(t, server.config()).SpawnProcess(t.Context(), ProcessRequest{LicenseKey: "CIRRUS-KEY", ProcessID: "worker-1"}); err != nil {
		t.Fatal(err)
	}

	if process := sentBody(t, server.requests[0])["process"]; !reflect.DeepEqual(process, map[string]any{"pid": "worker-1"}) {
		t.Errorf("The process is %v.", process)
	}
}

func parseTime(t *testing.T, value string) time.Time {
	t.Helper()

	date, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return date
}

func TestValidAnswerHasEveryValue(t *testing.T) {
	check, err := newTestClient(t, newTestServer(validBody).config()).Validate(t.Context(), ValidateRequest{LicenseKey: "ATLAS-KEY"})
	if err != nil {
		t.Fatal(err)
	}

	expected := LicenseCheck{
		Valid:  true,
		Status: StatusActive,
		License: &License{
			ID:          "lic00000000000001",
			Name:        "CIRRUS Team Floating Devices #0007",
			ExpiresAt:   new(parseTime(t, "2026-12-20T00:00:00Z")),
			ActivatedAt: new(parseTime(t, "2026-01-22T01:50:56Z")),
		},
		Entitlements:     []Entitlement{{Code: "API_ACCESS", Name: "API Access"}, {Code: "EXPORT_4K", Name: "4K Export"}},
		Limits:           Limits{MaxDevices: new(50), MaxProcesses: new(4)},
		Device:           &DeviceBinding{ID: "dev00000000000001", ExpiresAt: new(parseTime(t, "2026-09-26T13:44:45.123456789Z"))},
		Heartbeat:        HeartbeatSettings{Required: true, Interval: time.Hour, Grace: 30 * time.Minute},
		ProcessHeartbeat: ProcessHeartbeatSettings{Tracked: true, Interval: 5 * time.Minute},
		SignedAt:         testNow,
	}
	if !reflect.DeepEqual(check, expected) {
		t.Errorf("The answer is %+v.", check)
	}
}

func TestUnknownKeyHasOnlyTheReason(t *testing.T) {
	check, err := newTestClient(t, newTestServer(licenseNotFoundBody).config()).Validate(t.Context(), ValidateRequest{LicenseKey: "ATLAS-KEY"})
	if err != nil {
		t.Fatal(err)
	}

	expected := LicenseCheck{Reason: ReasonLicenseNotFound, Entitlements: []Entitlement{}, SignedAt: testNow}
	if !reflect.DeepEqual(check, expected) {
		t.Errorf("The answer is %+v.", check)
	}
}

func TestSuspendedLicenseHasItsStatusAndNoDevice(t *testing.T) {
	check, err := newTestClient(t, newTestServer(suspendedBody).config()).Claim(t.Context(), ClaimRequest{LicenseKey: "ATLAS-KEY"})
	if err != nil {
		t.Fatal(err)
	}

	expected := LicenseCheck{
		Status:       StatusSuspended,
		Reason:       ReasonSuspended,
		License:      &License{ID: "lic00000000000001"},
		Entitlements: []Entitlement{},
		SignedAt:     testNow,
	}
	if !reflect.DeepEqual(check, expected) {
		t.Errorf("The answer is %+v.", check)
	}
}

func TestNewStatusAndNewReasonAreKept(t *testing.T) {
	body := strings.ReplaceAll(suspendedBody, `"suspended"`, `"archived"`)
	check, err := newTestClient(t, newTestServer(body).config()).Validate(t.Context(), ValidateRequest{LicenseKey: "ATLAS-KEY"})
	if err != nil {
		t.Fatal(err)
	}

	if check.Valid || check.Status != "archived" || check.Reason != "archived" {
		t.Errorf("The answer is %+v.", check)
	}
}

func TestStartedTrialHasTheKeyAndTheCheck(t *testing.T) {
	start, err := newTestClient(t, newTestServer(trialStartedBody).config()).StartTrial(t.Context(), StartTrialRequest{})
	if err != nil {
		t.Fatal(err)
	}

	if start.LicenseKey != "TRIAL-7AB34-BAMJ7-SB9H4-QXJTT" || !start.Check.Valid || !start.Check.License.Trial || start.Check.SignedAt != testNow {
		t.Errorf("The answer is %+v.", start)
	}
}

func TestValidTrialWithoutAKeyIsUnreadable(t *testing.T) {
	body := strings.Replace(trialStartedBody, `"TRIAL-7AB34-BAMJ7-SB9H4-QXJTT"`, `null`, 1)

	_, err := newTestClient(t, newTestServer(body).config()).StartTrial(t.Context(), StartTrialRequest{})
	if !errors.Is(err, ErrUnreadableAnswer) {
		t.Errorf("The error is %v.", err)
	}
}

func TestEndedTrialHasTheKeyAndTheReason(t *testing.T) {
	body := strings.Replace(trialStartedBody, `"valid":true,"status":"active","expired":false,"reason":null`, `"valid":false,"status":"expired","expired":true,"reason":"expired"`, 1)

	start, err := newTestClient(t, newTestServer(body).config()).StartTrial(t.Context(), StartTrialRequest{})
	if err != nil {
		t.Fatal(err)
	}

	if start.LicenseKey != "TRIAL-7AB34-BAMJ7-SB9H4-QXJTT" || start.Check.Valid || start.Check.Reason != ReasonExpired || start.Check.Status != StatusExpired || !start.Check.License.Trial {
		t.Errorf("The answer is %+v.", start)
	}
}

func TestRefusedTrialStartHasNoKeyAndNoLicense(t *testing.T) {
	for _, reason := range []LicenseReason{ReasonTrialNotEnabled, ReasonTrialLimitReached} {
		body := strings.Replace(trialRefusedBody, "trial_not_enabled", string(reason), 1)
		start, err := newTestClient(t, newTestServer(body).config()).StartTrial(t.Context(), StartTrialRequest{})
		if err != nil {
			t.Fatal(err)
		}

		if start.LicenseKey != "" || start.Check.Valid || start.Check.Reason != reason || start.Check.License != nil {
			t.Errorf("The answer is %+v.", start)
		}
	}
}

func TestReleaseReturnsTheResult(t *testing.T) {
	for body, expected := range map[string]LicenseRelease{
		releasedBody: {Released: true, SignedAt: testNow},
		`{"released":false,"reason":"not_claimed"}`: {Reason: ReasonNotClaimed, SignedAt: testNow},
	} {
		release, err := newTestClient(t, newTestServer(body).config()).Release(t.Context(), ReleaseRequest{LicenseKey: "ATLAS-KEY"})
		if err != nil || release != expected {
			t.Errorf("The answer is %+v with the error %v.", release, err)
		}
	}
}

func TestCheckOutReturnsTheLicenseFile(t *testing.T) {
	checkOut, err := newTestClient(t, newTestServer(checkedOutBody).config()).CheckOut(t.Context(), CheckOutRequest{LicenseKey: "ATLAS-KEY"})
	if err != nil {
		t.Fatal(err)
	}

	expected := LicenseCheckOut{
		Valid:       true,
		LicenseFile: "-----BEGIN SEATIFY LICENSE FILE-----",
		IssuedAt:    new(parseTime(t, "2027-01-15T08:00:00Z")),
		ExpiresAt:   new(parseTime(t, "2027-02-14T08:00:00Z")),
		TTL:         30 * 24 * time.Hour,
		SignedAt:    testNow,
	}
	if !reflect.DeepEqual(checkOut, expected) {
		t.Errorf("The answer is %+v.", checkOut)
	}
}

func TestRefusedCheckOutHasOnlyTheReason(t *testing.T) {
	body := `{"valid":false,"reason":"not_claimed","certificate":null,"issued":null,"expires_at":null,"ttl":null}`
	checkOut, err := newTestClient(t, newTestServer(body).config()).CheckOut(t.Context(), CheckOutRequest{LicenseKey: "ATLAS-KEY"})
	if err != nil {
		t.Fatal(err)
	}

	if checkOut != (LicenseCheckOut{Reason: ReasonNotClaimed, SignedAt: testNow}) {
		t.Errorf("The answer is %+v.", checkOut)
	}
}

func TestValidCheckOutWithoutAFieldIsUnreadable(t *testing.T) {
	for _, value := range []string{`"-----BEGIN SEATIFY LICENSE FILE-----"`, `"2027-01-15T08:00:00Z"`, `"2027-02-14T08:00:00Z"`, `2592000`} {
		body := strings.Replace(checkedOutBody, value, "null", 1)

		_, err := newTestClient(t, newTestServer(body).config()).CheckOut(t.Context(), CheckOutRequest{LicenseKey: "ATLAS-KEY"})
		if !errors.Is(err, ErrUnreadableAnswer) {
			t.Errorf("The error without %s is %v.", value, err)
		}
	}
}

func TestSpawnReturnsTheProcess(t *testing.T) {
	check, err := newTestClient(t, newTestServer(spawnedBody).config()).SpawnProcess(t.Context(), ProcessRequest{LicenseKey: "CIRRUS-KEY"})
	if err != nil {
		t.Fatal(err)
	}

	expected := ProcessBinding{ID: "prc00000000000001", ProcessID: "4242", ExpiresAt: parseTime(t, "2026-09-26T13:27:43.5Z")}
	if !check.Valid || check.Process == nil || *check.Process != expected {
		t.Errorf("The answer is %+v.", check)
	}
	if check.ProcessHeartbeat != (ProcessHeartbeatSettings{Tracked: true, Interval: 5 * time.Minute, Grace: 2 * time.Minute}) {
		t.Errorf("The process settings are %+v.", check.ProcessHeartbeat)
	}
}

func TestFullDeviceRefusesTheSpawnAndKeepsTheBinding(t *testing.T) {
	check, err := newTestClient(t, newTestServer(processLimitReachedBody).config()).SpawnProcess(t.Context(), ProcessRequest{LicenseKey: "CIRRUS-KEY"})
	if err != nil {
		t.Fatal(err)
	}

	if check.Valid || check.Reason != ReasonProcessLimitReached || check.Status != StatusActive || check.Process != nil || check.Device == nil {
		t.Errorf("The answer is %+v.", check)
	}
}

func TestExitReturnsTheResult(t *testing.T) {
	for body, expected := range map[string]ProcessExit{
		exitedBody: {Exited: true, SignedAt: testNow},
		`{"exited":false,"reason":"process_not_spawned"}`: {Reason: ReasonProcessNotSpawned, SignedAt: testNow},
	} {
		exit, err := newTestClient(t, newTestServer(body).config()).ExitProcess(t.Context(), ProcessRequest{LicenseKey: "CIRRUS-KEY"})
		if err != nil || exit != expected {
			t.Errorf("The answer is %+v with the error %v.", exit, err)
		}
	}
}
