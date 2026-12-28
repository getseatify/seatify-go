package seatify

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"
)

type recordedBody struct {
	Key    string `json:"key"`
	Device struct {
		Fingerprint string `json:"fingerprint"`
		Hostname    string `json:"hostname"`
	} `json:"device"`
	User    *LicenseUser `json:"user"`
	Process struct {
		PID string `json:"pid"`
	} `json:"process"`
}

// The client sends the request of the file again, and the test compares both bodies.
func replay(t *testing.T, file string, call func(client *LicenseClient, body recordedBody)) {
	t.Helper()

	path := filepath.Join("testdata", "vectors", "recorded", file+".json")
	var vector recordedVector
	readVector(t, path, &vector)
	var request struct {
		Request struct {
			Body recordedBody `json:"body"`
		} `json:"request"`
	}
	readVector(t, path, &request)
	var raw struct {
		Request struct {
			Body map[string]any `json:"body"`
		} `json:"request"`
	}
	readVector(t, path, &raw)

	client := newVectorClient(t, vector.Request, map[string]string{vector.Request.SigningKeyID: vector.SigningPublicKey}, vector.Response)
	client.systemDetails = func() systemDetails { return systemDetails{} }
	client.deviceIdentity = Device{Fingerprint: request.Request.Body.Device.Fingerprint, Hostname: request.Request.Body.Device.Hostname}

	transport := client.httpClient.Transport
	client.httpClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if body := sentBody(t, req); !reflect.DeepEqual(body, raw.Request.Body) {
			t.Errorf("The body is %v.", body)
		}
		return transport.RoundTrip(req)
	})

	call(client, request.Request.Body)
}

func TestRecordedLicenseChecks(t *testing.T) {
	const (
		annual   = "ATLAS Annual Subscription #0017"
		floating = "CIRRUS Team Floating Devices #0007"
	)

	tests := []struct {
		file        string
		call        func(client *LicenseClient, body recordedBody) (LicenseCheck, error)
		reason      LicenseReason
		status      LicenseStatus
		licenseName string
		hasDevice   bool
		process     string
	}{
		{file: "claim-200", call: recordedClaim, status: StatusActive, licenseName: annual, hasDevice: true},
		{file: "validate-200", call: recordedValidate, status: StatusActive, licenseName: annual, hasDevice: true},
		{file: "validate-200-trial", call: recordedValidate, status: StatusActive, hasDevice: true},
		{file: "validate-200-license-not-found", call: recordedValidate, reason: ReasonLicenseNotFound},
		{file: "heartbeat-200-not-required", call: recordedHeartbeat, reason: ReasonHeartbeatNotRequired, status: StatusActive, licenseName: annual},
		{file: "spawn-200", call: recordedSpawn, status: StatusActive, licenseName: floating, hasDevice: true, process: "1001"},
		{file: "spawn-200-process-limit-reached", call: recordedSpawn, reason: ReasonProcessLimitReached, status: StatusActive, licenseName: floating, hasDevice: true},
		{file: "process-heartbeat-200", call: recordedProcessHeartbeat, status: StatusActive, licenseName: floating, hasDevice: true, process: "1001"},
		{file: "process-heartbeat-200-process-not-spawned", call: recordedProcessHeartbeat, reason: ReasonProcessNotSpawned, status: StatusActive, licenseName: floating, hasDevice: true},
	}

	for _, test := range tests {
		t.Run(test.file, func(t *testing.T) {
			replay(t, test.file, func(client *LicenseClient, body recordedBody) {
				check, err := test.call(client, body)
				if err != nil {
					t.Fatal(err)
				}

				if check.Valid != (test.reason == "") || check.Reason != test.reason || check.Status != test.status {
					t.Errorf("The answer is %+v.", check)
				}
				if (check.Device != nil) != test.hasDevice {
					t.Errorf("The device is %+v.", check.Device)
				}
				if check.License != nil && check.License.Name != test.licenseName || check.License == nil && test.licenseName != "" {
					t.Errorf("The license is %+v.", check.License)
				}
				if check.Process != nil && check.Process.ProcessID != test.process || check.Process == nil && test.process != "" {
					t.Errorf("The process is %+v.", check.Process)
				}
			})
		})
	}
}

func recordedClaim(client *LicenseClient, body recordedBody) (LicenseCheck, error) {
	return client.Claim(context.Background(), ClaimRequest{LicenseKey: body.Key, User: body.User})
}

func recordedValidate(client *LicenseClient, body recordedBody) (LicenseCheck, error) {
	return client.Validate(context.Background(), ValidateRequest{LicenseKey: body.Key})
}

func recordedHeartbeat(client *LicenseClient, body recordedBody) (LicenseCheck, error) {
	return client.Heartbeat(context.Background(), HeartbeatRequest{LicenseKey: body.Key})
}

func recordedSpawn(client *LicenseClient, body recordedBody) (LicenseCheck, error) {
	return client.SpawnProcess(context.Background(), ProcessRequest{LicenseKey: body.Key, ProcessID: body.Process.PID})
}

func recordedProcessHeartbeat(client *LicenseClient, body recordedBody) (LicenseCheck, error) {
	return client.ProcessHeartbeat(context.Background(), ProcessRequest{LicenseKey: body.Key, ProcessID: body.Process.PID})
}

func TestRecordedTrialStarts(t *testing.T) {
	for file, expected := range map[string]struct {
		key    string
		reason LicenseReason
	}{
		"start-trial-200":                   {key: "TRIAL-HPXVK-WYZDZ-ZVS24-H36SD-Z4J8Z"},
		"start-trial-200-again":             {key: "TRIAL-HPXVK-WYZDZ-ZVS24-H36SD-Z4J8Z"},
		"start-trial-200-expired":           {key: "TRIAL-PA27T-S39ST-2827P-T7Z4W-A63PX", reason: ReasonExpired},
		"start-trial-200-trial-not-enabled": {reason: ReasonTrialNotEnabled},
	} {
		t.Run(file, func(t *testing.T) {
			replay(t, file, func(client *LicenseClient, body recordedBody) {
				start, err := client.StartTrial(t.Context(), StartTrialRequest{User: body.User})
				if err != nil {
					t.Fatal(err)
				}

				if start.LicenseKey != expected.key || start.Check.Reason != expected.reason || start.Check.Valid != (expected.reason == "") {
					t.Errorf("The answer is %+v.", start)
				}
				if start.Check.License != nil && !start.Check.License.Trial {
					t.Errorf("The license is %+v.", start.Check.License)
				}
			})
		})
	}
}

func TestRecordedReleases(t *testing.T) {
	for file, reason := range map[string]LicenseReason{
		"release-200":                     "",
		"release-200-not-claimed":         ReasonNotClaimed,
		"release-200-release-not-allowed": ReasonReleaseNotAllowed,
	} {
		t.Run(file, func(t *testing.T) {
			replay(t, file, func(client *LicenseClient, body recordedBody) {
				release, err := client.Release(t.Context(), ReleaseRequest{LicenseKey: body.Key})
				if err != nil || release.Released != (reason == "") || release.Reason != reason {
					t.Errorf("The answer is %+v with the error %v.", release, err)
				}
			})
		})
	}
}

func TestRecordedExits(t *testing.T) {
	for file, reason := range map[string]LicenseReason{
		"exit-200":                     "",
		"exit-200-process-not-spawned": ReasonProcessNotSpawned,
	} {
		t.Run(file, func(t *testing.T) {
			replay(t, file, func(client *LicenseClient, body recordedBody) {
				exit, err := client.ExitProcess(t.Context(), ProcessRequest{LicenseKey: body.Key, ProcessID: body.Process.PID})
				if err != nil || exit.Exited != (reason == "") || exit.Reason != reason {
					t.Errorf("The answer is %+v with the error %v.", exit, err)
				}
			})
		})
	}
}

func TestRecordedCheckOuts(t *testing.T) {
	for file, expected := range map[string]struct {
		algorithm LicenseFileAlgorithm
		trial     bool
		reason    LicenseReason
	}{
		"check-out-200-plain":                          {algorithm: LicenseFilePlain},
		"check-out-200-encrypted":                      {algorithm: LicenseFileEncrypted},
		"check-out-200-trial":                          {algorithm: LicenseFilePlain, trial: true},
		"check-out-200-not-claimed":                    {reason: ReasonNotClaimed},
		"check-out-200-offline-validation-not-enabled": {reason: ReasonOfflineValidationNotEnabled},
	} {
		t.Run(file, func(t *testing.T) {
			replay(t, file, func(client *LicenseClient, body recordedBody) {
				checkOut, err := client.CheckOut(t.Context(), CheckOutRequest{LicenseKey: body.Key})
				if err != nil {
					t.Fatal(err)
				}
				if checkOut.Valid != (expected.reason == "") || checkOut.Reason != expected.reason {
					t.Fatalf("The answer is %+v.", checkOut)
				}
				if !checkOut.Valid {
					return
				}

				var vector recordedVector
				readVector(t, filepath.Join("testdata", "vectors", "recorded", file+".json"), &vector)
				contents, err := OpenLicenseFile(OpenLicenseFileRequest{
					LicenseFile:    checkOut.LicenseFile,
					LicenseKey:     body.Key,
					SigningKeys:    map[string]string{vector.Request.SigningKeyID: vector.SigningPublicKey},
					Algorithm:      expected.algorithm,
					DeviceIdentity: client.deviceIdentity,
				})
				if err != nil {
					t.Fatal(err)
				}

				if contents.License.Trial != expected.trial || contents.Meta.Scope == nil {
					t.Errorf("The contents are %+v.", contents)
				}
				if !contents.Meta.IssuedAt.Equal(*checkOut.IssuedAt) || !contents.Meta.ExpiresAt.Equal(*checkOut.ExpiresAt) || contents.Meta.TTL != checkOut.TTL {
					t.Errorf("The lifetime of the file is %+v.", contents.Meta)
				}

				check, err := contents.Check(LicenseFileCheckRequest{Now: checkOut.SignedAt})
				if err != nil || !check.Valid {
					t.Errorf("The check is %+v with the error %v.", check, err)
				}
			})
		})
	}
}

func TestRecordedUpdateChecks(t *testing.T) {
	tests := []struct {
		file      string
		version   string
		productID string
		reason    LicenseReason
		update    string
		expected  error
	}{
		{file: "update-200", version: "1.0.0+build.7", update: "1.2.0"},
		{file: "update-200-no-update", version: "99.0.0"},
		{file: "update-200-product-mismatch", version: "1.0.0", reason: ReasonProductMismatch},
		{file: "update-401", version: "1.0.0", expected: ErrInvalidLicenseKey},
		{file: "update-404", version: "1.0.0", productID: "zzzzzzzzzzzzzzzz", expected: ErrProductNotFound},
	}

	for _, test := range tests {
		t.Run(test.file, func(t *testing.T) {
			var vector recordedVector
			readVector(t, filepath.Join("testdata", "vectors", "recorded", test.file+".json"), &vector)
			if test.productID == "" {
				test.productID = testProductID
			}

			client, err := NewDistributionClient(DistributionClientConfig{
				ProductID:    test.productID,
				SigningKeyID: vector.Request.SigningKeyID,
				SigningKeys:  map[string]string{vector.Request.SigningKeyID: vector.SigningPublicKey},
				BaseURL:      "https://dist.seatify.test",
				HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if req.Method != vector.Request.Method || req.URL.String() != vector.Request.URL {
						t.Errorf("The request is %s %s.", req.Method, req.URL)
					}
					if req.Header.Get("Seatify-License-Key") != vector.Request.LicenseKey ||
						req.Header.Get("Seatify-Signing-Key") != vector.Request.SigningKeyID ||
						req.Header.Get("Seatify-Nonce") != vector.Request.Nonce {
						t.Errorf("The headers are %v.", req.Header)
					}
					return newTestResponse(req, vector.Response.Status, vector.Response.header(), vector.Response.Body), nil
				})},
			})
			if err != nil {
				t.Fatal(err)
			}
			client.newNonce = func() string { return vector.Request.Nonce }

			check, err := client.CheckForUpdate(t.Context(), UpdateRequest{
				Version:    test.version,
				LicenseKey: vector.Request.LicenseKey,
				Platform:   PlatformDarwin,
				Arch:       ArchARM64,
			})
			if test.expected != nil {
				if !errors.Is(err, test.expected) {
					t.Errorf("The error is %v.", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}

			if check.Valid != (test.reason == "") || check.Reason != test.reason || check.Current != test.version {
				t.Errorf("The answer is %+v.", check)
			}
			if test.update == "" {
				if check.Update != nil {
					t.Errorf("The update is %+v.", check.Update)
				}
				return
			}

			update := check.Update
			if update == nil || update.Version != test.update || len(update.Artifacts) != 3 || update.Artifact == nil || update.Artifact.Arch != ArchUniversal {
				t.Fatalf("The update is %+v.", update)
			}
			file := filepath.Join("testdata", "vectors", "recorded", "update-200-artifact.bin")
			if err := client.Verify(*update.Artifact, file); err != nil {
				t.Errorf("The recorded file gives the error %v.", err)
			}
			if err := client.Verify(update.Artifacts[1], file); !errors.Is(err, ErrInvalidArtifact) {
				t.Errorf("The file of another artifact gives the error %v.", err)
			}
		})
	}
}
