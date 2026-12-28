package seatify

import (
	"context"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const (
	soonText = "2027-01-15T08:30:00Z"
	soon     = 30 * time.Minute
)

var (
	// The validation shows the same license as the default file of testLicenseFile.
	matchingValidBody = strings.NewReplacer(
		"CIRRUS Team Floating Devices #0007", "ATLAS Perpetual Desktop #0016",
		"2026-12-20T00:00:00Z", "2027-06-01T00:00:00Z",
		`{"code":"EXPORT_4K","name":"4K Export"}`, `{"code":"AUDIT_LOG","name":"Audit Log"}`,
		`"limits":{"max_devices":50,"max_seats":null,"max_processes":4}`, `"limits":{"max_devices":6,"max_seats":null,"max_processes":1}`,
	).Replace(untrackedValidBody)
	matchingProcessesBody = strings.Replace(matchingValidBody, processesNotTracked, `"process_heartbeat":{"tracked":true,"interval_seconds":300,"grace_seconds":120}`, 1)
	expiringBody          = strings.Replace(matchingValidBody, "2027-06-01T00:00:00Z", soonText, 1)
	expiredBody           = strings.Replace(trialEndedBody, `,"trial":true`, "", 1)
	trialEndsSoonBody     = strings.Replace(trialValidBody, trialExpiresAtText, soonText, 1)
	trialLimitBody        = strings.Replace(trialRefusedBody, "trial_not_enabled", "trial_limit_reached", 1)
	leaseEndedBody        = trackedRefusalBody(ReasonNotClaimed)
)

func trackedRefusalBody(reason LicenseReason) string {
	return strings.NewReplacer(`"valid":true`, `"valid":false`, `"reason":null`, `"reason":"`+string(reason)+`"`).Replace(validBody)
}

func runScheduleTest(t *testing.T, test func(h *managerTest)) {
	t.Helper()
	runManagerTest(t, func(h *managerTest) {
		for path, answer := range map[string]string{
			"claim": validBody, "validate": validBody, "heartbeat": validBody, "processes/spawn": spawnedBody,
			"processes/heartbeat": spawnedBody, "processes/exit": exitedBody,
		} {
			h.transport.set(path, answer)
		}
		test(h)
	})
}

func (h *managerTest) saveTracked() {
	h.t.Helper()
	h.save(storedLicense{LicenseFile: checkedOutFile, HeartbeatSeconds: 3600, ProcessHeartbeatSeconds: 300})
}

func (h *managerTest) answerOnlyHeartbeats() {
	for _, path := range []string{"claim", "validate", "heartbeat"} {
		h.transport.set(path, heartbeatBody)
	}
}

func TestStartFromTheFileSendsAHeartbeatAndSpawnsBeforeItReturns(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.saveTracked()
		h.transport.delays["heartbeat"] = time.Second
		h.transport.delays["processes/spawn"] = time.Second

		manager := h.startedManager()

		h.expectKind(manager, StateLicensed)
		h.expectRequests("heartbeat 0s", "processes/spawn 1s")
	})
}

func TestActivationSpawnsAndStoresTheIntervals(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.expectNoError(h.manager().Activate(h.t.Context(), ActivateRequest{LicenseKey: testLicenseKey}))

		h.expectPaths("claim", "check-out", "processes/spawn")
		if stored := h.stored(); stored.HeartbeatSeconds != 3600 || stored.ProcessHeartbeatSeconds != 300 {
			t.Errorf("The stored license is %+v.", stored)
		}
	})
}

func TestActivationOverTheProcessLimitIsRefusedWithoutAnError(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.transport.set("processes/spawn", processLimitReachedBody)
		manager := h.manager()

		h.expectNoError(manager.Activate(h.t.Context(), ActivateRequest{LicenseKey: testLicenseKey}))

		h.expectRefused(manager, ReasonProcessLimitReached)
		if h.stored().LicenseKey != testLicenseKey {
			t.Error("The key is not stored.")
		}
	})
}

func TestEachHeartbeatIsSentATenthOfItsIntervalEarly(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.saveTracked()
		h.startedManager()

		h.waitUntil(9 * time.Minute)

		h.expectRequests("heartbeat 0s", "processes/spawn 0s", "validate 0s", "check-out 0s",
			"processes/heartbeat 4m30s", "processes/heartbeat 9m0s")

		h.waitUntil(59 * time.Minute)
		heartbeats := 0
		for i, path := range h.transport.sentPaths() {
			if path == "heartbeat" && i > 0 {
				heartbeats++
				if sent := h.transport.times[i]; sent != 59*time.Minute {
					t.Errorf("The heartbeat was sent at %v.", sent)
				}
			}
		}
		if heartbeats != 1 {
			t.Errorf("The number of later heartbeats is %d.", heartbeats)
		}
	})
}

// The new time of the device ends the license file, and the schedule notices it within an hour.
func TestScheduleReadsTheClockAtLeastOnceAnHour(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: testLicenseFile{licenseExpiresAt: "2027-01-20T00:00:00Z"}.build()})
		h.transport.set("validate", strings.Replace(matchingValidBody, "2027-06-01T00:00:00Z", "2027-01-20T00:00:00Z", 1))
		manager := h.startedManager()
		h.waitUntil(time.Minute)
		h.transport.goOffline()

		h.clock.set(testNow.Add(10 * day))
		h.waitUntil(time.Hour)

		h.expectRequests("validate 0s", "validate 1h0m0s")
		h.expectRefused(manager, ReasonExpired)
	})
}

func TestLatestSeenTimeIsStoredWhileTheApplicationRuns(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		h.transport.set("validate", matchingValidBody)
		h.startedManager()

		h.waitUntil(5 * time.Hour)

		seen := h.stored().LatestSeenAt
		h.expectTime(&seen, testNow.Add(5*time.Hour))
	})
}

func TestWorkThatBecameDueWhileTheDeviceSleptRunsWithinAMinuteAfterTheWake(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.answerOnlyHeartbeats()
		h.algorithm = ""
		h.save(storedLicense{HeartbeatSeconds: 3600})
		h.startedManager()
		h.waitUntil(90 * time.Second)

		h.clock.advance(8 * time.Hour)
		h.waitUntil(8*time.Hour + 2*time.Minute)

		h.expectRequests("validate 0s", "heartbeat 0s", "heartbeat 8h2m0s")
	})
}

func TestLicenseIsValidatedAgainAfterTheRefreshInterval(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.algorithm = ""
		h.retryInterval = 10 * time.Minute
		h.save(storedLicense{})
		manager := h.startedManager()

		h.waitUntil(7 * day)
		h.expectRequests("validate 0s", "validate 168h0m0s")

		h.transport.goOffline()
		h.waitUntil(14*day + 10*time.Minute)
		h.expectRequests("validate 0s", "validate 168h0m0s", "validate 336h0m0s", "validate 336h10m0s")
		h.expectUnverified(manager, ErrNetwork)
	})
}

func TestRunningTrialEndsAtItsExpiryWithoutARequest(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		file := testLicenseFile{trial: true, licenseExpiresAt: soonText}.build()
		h.save(storedLicense{LicenseFile: file, Trial: true})
		h.transport.set("validate", trialEndsSoonBody)
		h.transport.set("check-out", checkOutBody(file))
		manager := h.startedManager()
		h.waitUntil(soon - time.Second)
		h.expectKind(manager, StateTrial)

		h.waitUntil(soon)

		if license := h.expectKind(manager, StateTrialEnded).License; !license.Expired || license.Status != StatusExpired {
			t.Errorf("The license is %+v.", license)
		}
		h.expectPaths("validate", "check-out")

		h.transport.set("validate", trialEndedBody)
		h.expectNoError(manager.Refresh(h.t.Context()))
		h.expectKind(manager, StateTrialEnded)
	})
}

func TestRunningLicenseIsValidatedAgainAtItsExpiry(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		file := testLicenseFile{licenseExpiresAt: soonText}.build()
		h.save(storedLicense{LicenseFile: file})
		h.transport.set("validate", expiringBody)
		manager := h.startedManager()
		h.waitUntil(soon - time.Second)
		h.expectKind(manager, StateLicensed)

		h.transport.set("validate", expiredBody)
		h.waitUntil(soon)

		h.expectRefused(manager, ReasonExpired)
		h.expectRequests("validate 0s", "validate 30m0s")
		if h.stored().LicenseFile != "" {
			t.Error("The license file is still stored.")
		}
	})
}

func TestRunningLicenseWithoutANetworkEndsAtTheEndOfItsGracePeriod(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: testLicenseFile{licenseExpiresAt: soonText, gracePeriod: 20 * time.Minute}.build()})
		h.transport.set("validate", expiringBody)
		manager := h.startedManager()
		h.waitUntil(soon - time.Second)
		h.transport.goOffline()

		h.waitUntil(soon + 20*time.Minute - time.Second)
		if license := h.expectKind(manager, StateLicensed).License; license.Status != StatusGrace {
			t.Errorf("The status is %s.", license.Status)
		}

		h.waitUntil(soon + 20*time.Minute)
		h.expectRefused(manager, ReasonExpired)
	})
}

func TestLicenseThatKeepsAccessIsValidatedOnceAtItsExpiry(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: testLicenseFile{licenseExpiresAt: soonText, strategy: StrategyKeepAccess}.build()})
		h.transport.set("validate", expiringBody)
		manager := h.startedManager()
		h.waitUntil(soon - time.Second)

		h.transport.set("validate", strings.Replace(expiringBody, `"status":"active","expired":false`, `"status":"expired","expired":true`, 1))
		h.waitUntil(soon + 5*time.Hour)

		if license := h.expectKind(manager, StateLicensed).License; !license.Expired || license.Status != StatusExpired {
			t.Errorf("The license is %+v.", license)
		}
		h.expectRequests("validate 0s", "validate 30m0s")
	})
}

func TestGracePeriodOfUnknownLengthIsValidatedAgainAfterTheRetryInterval(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.algorithm = ""
		h.retryInterval = 10 * time.Minute
		h.save(storedLicense{})
		h.transport.set("validate", strings.NewReplacer(
			"2026-12-20T00:00:00Z", "2027-01-15T07:00:00Z", `"status":"active"`, `"status":"grace"`,
		).Replace(untrackedValidBody))
		manager := h.startedManager()
		if license := h.expectKind(manager, StateLicensed).License; license.Status != StatusGrace {
			t.Errorf("The status is %s.", license.Status)
		}

		h.waitUntil(15 * time.Minute)
		h.transport.set("validate", expiredBody)
		h.waitUntil(20 * time.Minute)

		h.expectRefused(manager, ReasonExpired)
		h.expectRequests("validate 0s", "validate 10m0s", "validate 20m0s")
	})
}

func TestFailedHeartbeatIsSentAgainAfterAQuarterOfTheInterval(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile, HeartbeatSeconds: 3600})
		h.transport.goOffline()
		manager := h.startedManager()
		h.waitUntil(14 * time.Minute)
		h.expectUnverified(manager, ErrNetwork)

		h.transport.set("heartbeat", heartbeatBody)
		h.waitUntil(15 * time.Minute)

		h.expectKind(manager, StateLicensed)
		h.expectRequests("heartbeat 0s", "validate 0s", "heartbeat 15m0s")
	})
}

func TestRefreshWithoutANetworkSendsNoHeartbeatAndNoSpawn(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.saveTracked()
		manager := h.startedManager()
		h.waitUntil(time.Minute)
		h.transport.goOffline()

		h.expectError(manager.Refresh(h.t.Context()), ErrNetwork)

		h.expectKind(manager, StateLicensed)
		h.expectPaths("heartbeat", "processes/spawn", "validate", "check-out", "validate")
	})
}

func TestHeartbeatThatIsDueWaitsWhenTheValidationHasNoNetwork(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.refreshInterval = 59 * time.Minute
		h.answerOnlyHeartbeats()
		h.save(storedLicense{LicenseFile: checkedOutFile, HeartbeatSeconds: 3600})
		h.startedManager()
		h.waitUntil(time.Minute)
		h.transport.goOffline()

		h.waitUntil(75 * time.Minute)

		h.expectRequests("heartbeat 0s", "validate 0s", "check-out 0s", "validate 59m0s", "heartbeat 1h14m0s")
	})
}

func TestHeartbeatsBeginWhenARefreshShowsThatThePolicyRequiresThem(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.algorithm = ""
		h.answerOnlyHeartbeats()
		h.transport.set("validate", untrackedValidBody)
		h.save(storedLicense{})
		manager := h.startedManager()
		h.waitUntil(time.Minute)

		h.transport.set("validate", heartbeatBody)
		h.expectNoError(manager.Refresh(h.t.Context()))
		h.waitUntil(time.Hour)

		h.expectRequests("validate 0s", "validate 1m0s", "heartbeat 1m0s", "heartbeat 1h0m0s")
	})
}

func TestFailedCheckOutIsTriedAgainAfterTheRetryInterval(t *testing.T) {
	for name, test := range map[string]struct {
		file     string
		begin    func(h *managerTest, manager *LicenseManager)
		expected []string
	}{
		"an activation": {
			begin: func(h *managerTest, manager *LicenseManager) {
				h.expectNoError(manager.Activate(h.t.Context(), ActivateRequest{LicenseKey: testLicenseKey}))
			},
			expected: []string{"claim 0s", "check-out 0s", "validate 10m0s", "check-out 10m0s"},
		},
		"a trial start": {
			file: testLicenseFile{trial: true, licenseExpiresAt: trialExpiresAtText}.build(),
			begin: func(h *managerTest, manager *LicenseManager) {
				h.transport.set("start-trial", trialStartBody(trialValidBody))
				h.transport.set("validate", trialValidBody)
				h.expectNoError(manager.StartTrial(h.t.Context(), ManagedTrialRequest{}))
			},
			expected: []string{"start-trial 0s", "check-out 0s", "validate 10m0s", "check-out 10m0s"},
		},
		"a validation without a file": {
			begin: func(h *managerTest, manager *LicenseManager) {
				h.save(storedLicense{})
				manager.Start(h.t.Context())
			},
			expected: []string{"validate 0s", "check-out 0s", "validate 10m0s", "check-out 10m0s"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				h.retryInterval = 10 * time.Minute
				h.transport.set("check-out", "")
				test.begin(h, h.manager())
				file := test.file
				if file == "" {
					file = checkedOutFile
				}
				h.transport.set("check-out", checkOutBody(file))

				h.waitUntil(time.Hour)

				h.expectRequests(test.expected...)
				if h.stored().LicenseFile != file {
					t.Error("The license file is not stored.")
				}
			})
		})
	}
}

func TestPolicyWithoutLicenseFilesIsNotCheckedOutAgainAfterTheRetryInterval(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.retryInterval = 10 * time.Minute
		h.save(storedLicense{})
		h.transport.set("check-out", checkOutNotEnabledBody)
		h.startedManager()

		h.waitUntil(5 * time.Hour)

		h.expectPaths("validate", "check-out")
	})
}

// A new check-out gives the same file, so it must not run at each retry.
func TestCheckedOutFileOfAnotherAlgorithmIsNotTriedAgainSoon(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{})
		h.transport.set("check-out", checkOutBody(testLicenseFile{algorithm: LicenseFileEncrypted}.build()))
		manager := h.startedManager()

		h.waitUntil(6 * day)

		h.expectKind(manager, StateLicensed)
		h.expectError(manager.LastError(), ErrInvalidLicenseFile)
		h.expectPaths("validate", "check-out")
	})
}

func TestFileThatCannotBeRenewedIsTriedAgainWhenItExpires(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: testLicenseFile{issued: "2027-01-14T10:00:00Z", expiry: "2027-01-15T10:00:00Z"}.build()})
		h.transport.set("validate", matchingValidBody)
		h.transport.set("check-out", checkOutBody(testLicenseFile{algorithm: LicenseFileEncrypted}.build()))
		h.startedManager()

		h.waitUntil(2 * time.Hour)

		h.expectRequests("validate 0s", "check-out 0s", "validate 2h0m0s", "check-out 2h0m0s")
	})
}

func (h *managerTest) startTrialOffline() *LicenseManager {
	h.t.Helper()
	manager := h.startedManager()
	h.expectError(manager.StartTrial(h.t.Context(), ManagedTrialRequest{User: testUser}), ErrNetwork)
	h.expectKind(manager, StateUnlicensed)
	if !manager.TrialStartPending() {
		h.t.Fatal("The trial start is not pending.")
	}
	h.transport.set("start-trial", trialStartBody(trialValidBody))
	h.transport.set("check-out", checkOutBody(testLicenseFile{trial: true, licenseExpiresAt: trialExpiresAtText}.build()))
	return manager
}

func TestPendingTrialStartIsSentAgainAfterTheRetryInterval(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.retryInterval = 10 * time.Minute
		manager := h.startTrialOffline()
		h.transport.set("start-trial", "")
		h.waitUntil(15 * time.Minute)
		if !manager.TrialStartPending() {
			t.Error("The trial start is not pending after the second try.")
		}

		h.transport.set("start-trial", trialStartBody(trialValidBody))
		h.waitUntil(20 * time.Minute)

		h.expectKind(manager, StateTrial)
		h.expectRequests("start-trial 0s", "start-trial 10m0s", "start-trial 20m0s", "check-out 20m0s")
		if manager.TrialStartPending() || manager.StoredUser() == nil || *manager.StoredUser() != *testUser {
			t.Errorf("The user is %+v.", manager.StoredUser())
		}
	})
}

func TestRefusedRetryEndsThePendingTrialStart(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		manager := h.startTrialOffline()
		h.transport.set("start-trial", trialLimitBody)

		h.waitUntil(10 * time.Hour)

		if manager.TrialStartPending() {
			t.Error("The trial start is still pending.")
		}
		h.expectKind(manager, StateUnlicensed)
		h.expectNothingStored()
		h.expectRequests("start-trial 0s", "start-trial 1h0m0s")
	})
}

func TestRefusedTrialStartIsNotPending(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.transport.set("start-trial", trialLimitBody)
		manager := h.startedManager()

		h.expectRefusalError(manager.StartTrial(h.t.Context(), ManagedTrialRequest{}), ReasonTrialLimitReached)

		if manager.TrialStartPending() {
			t.Error("The trial start is pending.")
		}
	})
}

func TestRateLimitedTrialStartWaitsForRetryAfter(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.transport.limit("start-trial", "7200")
		manager := h.startedManager()
		h.expectError(manager.StartTrial(h.t.Context(), ManagedTrialRequest{}), ErrRateLimited)
		if !manager.TrialStartPending() {
			t.Error("The trial start is not pending.")
		}

		h.waitUntil(2 * time.Hour)

		h.expectRequests("start-trial 0s", "start-trial 2h0m0s")
	})
}

func TestCallEndsThePendingTrialStart(t *testing.T) {
	for name, call := range map[string]func(*LicenseManager){
		"Forget":  func(m *LicenseManager) { _ = m.Forget(context.Background()) },
		"Release": func(m *LicenseManager) { _ = m.Release(context.Background()) },
		"Stop":    func(m *LicenseManager) { m.Stop(context.Background()) },
		"Activate": func(m *LicenseManager) {
			_ = m.Activate(context.Background(), ActivateRequest{LicenseKey: testLicenseKey})
		},
		"ImportLicense": func(m *LicenseManager) {
			_ = m.ImportLicense(context.Background(), ImportLicenseRequest{LicenseKey: testLicenseKey})
		},
	} {
		t.Run(name, func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				h.transport.set("claim", "")
				manager := h.startTrialOffline()

				call(manager)
				h.waitUntil(10 * time.Hour)

				if manager.TrialStartPending() {
					t.Error("The trial start is still pending.")
				}
				h.expectKind(manager, StateUnlicensed)
				if paths := strings.Join(h.transport.sentPaths(), " "); strings.Count(paths, "start-trial") != 1 {
					t.Errorf("The requests are %s.", paths)
				}
			})
		})
	}
}

func TestCanceledTrialStartIsNotPending(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.transport.set("start-trial", trialStartBody(trialValidBody))
		h.transport.delays["start-trial"] = time.Minute
		manager := h.startedManager()
		ctx, cancel := context.WithCancel(h.t.Context())
		time.AfterFunc(time.Second, cancel)

		h.expectError(manager.StartTrial(ctx, ManagedTrialRequest{}), context.Canceled)
		h.waitUntil(10 * time.Hour)

		h.expectKind(manager, StateUnlicensed)
		h.expectPaths("start-trial")
	})
}

func TestTrialStartWhoseTimeLimitEndedIsSentAgainImmediately(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.algorithm = ""
		h.transport.set("start-trial", trialStartBody(trialValidBody))
		h.transport.delays["start-trial"] = 5 * time.Second
		manager := h.startedManager()
		ctx, cancel := context.WithTimeout(h.t.Context(), 3*time.Second)
		defer cancel()

		h.expectError(manager.StartTrial(ctx, ManagedTrialRequest{}), context.DeadlineExceeded)
		if !manager.TrialStartPending() {
			t.Error("The trial start is not pending.")
		}
		h.waitUntil(8 * time.Second)

		h.expectKind(manager, StateTrial)
		h.expectRequests("start-trial 0s", "start-trial 3s")
	})
}

// An application often limits the time of its start. The validation then still finishes.
func TestValidationRunsInTheBackgroundWhenTheContextOfACallEnds(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.algorithm = ""
		h.save(storedLicense{})
		h.transport.delays["validate"] = 5 * time.Second
		manager := h.manager()
		ctx, cancel := context.WithTimeout(h.t.Context(), 3*time.Second)
		defer cancel()

		manager.Start(ctx)
		h.expectUnverified(manager, context.DeadlineExceeded)
		h.waitUntil(8 * time.Second)

		h.expectKind(manager, StateLicensed)
		h.expectRequests("validate 0s", "validate 3s")
	})
}

func TestRateLimitedValidationIsSentAgainAfterRetryAfter(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.algorithm = ""
		h.save(storedLicense{})
		h.transport.limit("validate", "7200")
		manager := h.startedManager()
		h.expectUnverified(manager, ErrRateLimited)
		h.waitUntil(time.Hour)

		h.transport.set("validate", untrackedValidBody)
		h.waitUntil(2 * time.Hour)

		h.expectKind(manager, StateLicensed)
		h.expectRequests("validate 0s", "validate 2h0m0s")
	})
}

func TestRateLimitedValidationIsNotSentEarlyAtTheExpiryOfTheLicense(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: testLicenseFile{licenseExpiresAt: soonText, gracePeriod: 5 * time.Hour}.build()})
		h.transport.limit("validate", "7200")
		manager := h.startedManager()

		h.waitUntil(2 * time.Hour)

		h.expectKind(manager, StateLicensed)
		h.expectRequests("validate 0s", "validate 2h0m0s")
	})
}

func TestLongRetryAfterDoesNotKeepTheAccessAfterTheEndOfTheFile(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: testLicenseFile{expiry: "2027-01-15T18:00:00Z"}.build()})
		h.transport.limit("validate", "4294967295")
		manager := h.startedManager()
		h.expectKind(manager, StateLicensed)

		h.waitUntil(24 * time.Hour)

		h.expectUnverified(manager, ErrLicenseFileExpired)
		h.expectRequests("validate 0s", "validate 24h0m0s")
	})
}

func TestRateLimitedHeartbeatIsSentAgainAfterRetryAfter(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile, HeartbeatSeconds: 3600})
		h.transport.limit("heartbeat", "7000")
		h.transport.set("validate", "")
		manager := h.startedManager()
		h.waitUntil(time.Hour)

		h.transport.set("heartbeat", heartbeatBody)
		h.waitUntil(7000 * time.Second)

		h.expectKind(manager, StateLicensed)
		h.expectRequests("heartbeat 0s", "validate 0s", "validate 1h0m0s", "heartbeat 1h56m40s")
	})
}

func TestHeartbeatThatWaitsPastTheEndOfItsLeaseEndsTheLease(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.answerOnlyHeartbeats()
		h.save(storedLicense{LicenseFile: checkedOutFile, HeartbeatSeconds: 3600})
		manager := h.startedManager()
		h.waitUntil(time.Minute)
		h.transport.limit("heartbeat", "7200")

		h.waitUntil(90*time.Minute - time.Second)
		h.expectKind(manager, StateLicensed)
		h.waitUntil(90 * time.Minute)

		h.expectUnverified(manager, ErrRateLimited)
		h.expectRequests("heartbeat 0s", "validate 0s", "check-out 0s", "heartbeat 59m0s")
	})
}

func TestLeaseOfASlowClaimIsMeasuredFromTheTimeOfSending(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.algorithm = ""
		h.transport.set("claim", heartbeatBody)
		h.transport.limit("heartbeat", "72000")
		h.transport.delays["claim"] = 10 * time.Minute
		manager := h.manager()
		h.expectNoError(manager.Activate(h.t.Context(), ActivateRequest{LicenseKey: testLicenseKey}))

		h.waitUntil(90*time.Minute - time.Second)
		h.expectKind(manager, StateLicensed)
		h.waitUntil(90 * time.Minute)

		h.expectUnverified(manager, ErrRateLimited)
	})
}

func TestValidationThatMatchesARecentFileKeepsTheFile(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		h.transport.set("validate", matchingValidBody)
		manager := h.startedManager()

		h.waitUntil(time.Hour)

		h.expectPaths("validate")
		if h.stored().LicenseFile != checkedOutFile {
			t.Error("The stored file changed.")
		}
		license := h.expectKind(manager, StateLicensed).License
		h.expectTime(&license.VerifiedAt, testNow)
		h.expectTime(license.LicenseFileExpiresAt, fileExpiresAt)
	})
}

func TestValidationChecksOutANewFileWhenTheFileIsOlderThanTheRefreshInterval(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		h.transport.set("validate", matchingValidBody)
		h.startedManager()

		h.waitUntil(7 * day)

		h.expectRequests("validate 0s", "validate 168h0m0s", "check-out 168h0m0s")
	})
}

func TestFileIsRenewedWhenAQuarterOfItsLifetimeIsLeft(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: testLicenseFile{expiry: "2027-01-16T08:00:00Z"}.build()})
		h.transport.set("validate", matchingValidBody)
		h.startedManager()

		h.waitUntil(18 * time.Hour)

		h.expectRequests("validate 0s", "validate 18h0m0s", "check-out 18h0m0s")
	})
}

func TestValidationChecksOutANewFileWhenTheLicenseChanged(t *testing.T) {
	for name, change := range map[string][2]string{
		"the name":         {"Desktop #0016", "Desktop #0017"},
		"the expiry date":  {"2027-06-01T00:00:00Z", "2027-07-01T00:00:00Z"},
		"no expiry date":   {`"2027-06-01T00:00:00Z"`, "null"},
		"the trial":        {`"activated_at":"2026-01-22T01:50:56Z"}`, `"activated_at":"2026-01-22T01:50:56Z","trial":true}`},
		"the entitlements": {`{"code":"AUDIT_LOG","name":"Audit Log"}`, `{"code":"EXPORT_4K","name":"4K Export"}`},
		"the limits":       {`"max_devices":6`, `"max_devices":7`},
		"a removed limit":  {`"max_devices":6`, `"max_devices":null`},
	} {
		t.Run(name, func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				h.save(storedLicense{LicenseFile: checkedOutFile})
				body := strings.Replace(matchingValidBody, change[0], change[1], 1)
				if body == matchingValidBody {
					t.Fatal("The answer did not change.")
				}
				h.transport.set("validate", body)

				h.startedManager()
				synctest.Wait()

				h.expectPaths("validate", "check-out")
			})
		})
	}
}

func TestLicenseFileFollowsAPolicyThatStartsOrStopsRequiringHeartbeats(t *testing.T) {
	withHeartbeats := testLicenseFile{heartbeat: `{"required":true,"interval_seconds":3600,"grace_seconds":1800}`}.build()
	matchingHeartbeatBody := strings.Replace(matchingValidBody, heartbeatNotRequired, heartbeatRequired, 1)

	t.Run("starts", func(t *testing.T) {
		runManagerTest(t, func(h *managerTest) {
			h.save(storedLicense{LicenseFile: checkedOutFile})
			h.transport.set("validate", matchingHeartbeatBody)
			h.transport.set("check-out", checkOutBody(withHeartbeats))
			h.transport.set("heartbeat", matchingHeartbeatBody)
			manager := h.startedManager()
			synctest.Wait()
			h.expectKind(manager, StateLicensed)
			h.expectPaths("validate", "check-out", "heartbeat")

			manager.Stop(h.t.Context())
			h.transport.goOffline()
			h.expectUnverified(h.startedManager(), ErrNetwork)
		})
	})

	t.Run("stops", func(t *testing.T) {
		runManagerTest(t, func(h *managerTest) {
			h.save(storedLicense{LicenseFile: withHeartbeats})
			h.transport.set("validate", matchingHeartbeatBody)
			h.transport.set("heartbeat", matchingHeartbeatBody)
			manager := h.startedManager()
			h.waitUntil(time.Minute)
			h.expectPaths("heartbeat", "validate")

			h.transport.set("validate", matchingValidBody)
			h.transport.set("heartbeat", refusedBody(ReasonHeartbeatNotRequired))
			h.waitUntil(5 * time.Hour)
			h.expectKind(manager, StateLicensed)
			h.expectRequests("heartbeat 0s", "validate 0s", "heartbeat 59m0s", "validate 59m1s", "check-out 59m1s")

			manager.Stop(h.t.Context())
			h.transport.goOffline()
			h.expectKind(h.startedManager(), StateLicensed)
		})
	})
}

func TestLicenseFileFollowsAPolicyThatStartsOrStopsTrackingProcesses(t *testing.T) {
	for name, file := range map[string]string{"starts": noProcessesFile, "starts, with an older file": checkedOutFile} {
		t.Run(name, func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				h.save(storedLicense{LicenseFile: file})
				h.transport.set("validate", matchingProcessesBody)
				h.transport.set("check-out", checkOutBody(processesFile))
				h.transport.set("processes/spawn", processSpawnedBody)
				h.transport.set("processes/exit", exitedBody)
				manager := h.startedManager()
				synctest.Wait()
				h.expectKind(manager, StateLicensed)
				h.expectPaths("validate", "check-out", "processes/spawn")

				manager.Stop(h.t.Context())
				h.transport.goOffline()
				h.expectUnverified(h.startedManager(), ErrNetwork)
			})
		})
	}

	t.Run("stops", func(t *testing.T) {
		runManagerTest(t, func(h *managerTest) {
			h.save(storedLicense{LicenseFile: processesFile})
			h.transport.set("validate", matchingProcessesBody)
			h.transport.set("processes/spawn", processSpawnedBody)
			manager := h.startedManager()
			h.waitUntil(time.Minute)
			h.expectPaths("processes/spawn", "validate")

			h.transport.set("validate", matchingValidBody)
			h.transport.set("check-out", checkOutBody(noProcessesFile))
			h.transport.set("processes/heartbeat", refusedBody(ReasonProcessTrackingNotEnabled))
			h.waitUntil(5 * time.Hour)
			h.expectKind(manager, StateLicensed)
			h.expectRequests("processes/spawn 0s", "validate 0s", "processes/heartbeat 4m30s", "validate 4m31s", "check-out 4m31s")

			manager.Stop(h.t.Context())
			h.transport.goOffline()
			h.expectKind(h.startedManager(), StateLicensed)
		})
	})
}

func TestValidationComparesTheProcessSettingsWithTheFile(t *testing.T) {
	for name, test := range map[string]struct {
		file, validation string
		isRenewed        bool
	}{
		"the same settings":      {processesFile, matchingProcessesBody, false},
		"another interval":       {processesFile, strings.Replace(matchingProcessesBody, `"interval_seconds":300`, `"interval_seconds":600`, 1), true},
		"another grace period":   {processesFile, strings.Replace(matchingProcessesBody, `"grace_seconds":120`, `"grace_seconds":60`, 1), true},
		"not tracked":            {noProcessesFile, matchingValidBody, false},
		"an older file":          {checkedOutFile, matchingValidBody, false},
		"an older file, tracked": {checkedOutFile, matchingProcessesBody, true},
	} {
		t.Run(name, func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				h.save(storedLicense{LicenseFile: test.file})
				h.transport.set("validate", test.validation)
				h.transport.set("processes/spawn", processSpawnedBody)

				h.startedManager()
				synctest.Wait()

				if isRenewed := slices.Contains(h.transport.sentPaths(), "check-out"); isRenewed != test.isRenewed {
					t.Errorf("The requests are %v.", h.transport.sentPaths())
				}
			})
		})
	}
}

func TestEntitlementsAreComparedInAnyOrder(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		first, second := `{"code":"API_ACCESS","name":"API Access"}`, `{"code":"AUDIT_LOG","name":"Audit Log"}`
		body := strings.Replace(matchingValidBody, first+","+second, second+","+first, 1)
		if body == matchingValidBody {
			t.Fatal("The answer did not change.")
		}
		h.transport.set("validate", body)

		h.startedManager()
		synctest.Wait()

		h.expectPaths("validate")
	})
}

func TestFailedCheckOutOfAFileThatNeedsRenewalIsTriedAgainAfterTheRetryInterval(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.retryInterval = 10 * time.Minute
		h.save(storedLicense{LicenseFile: testLicenseFile{issued: "2027-01-14T10:00:00Z", expiry: "2027-01-15T10:00:00Z"}.build()})
		h.transport.set("validate", matchingValidBody)
		h.transport.set("check-out", "")
		h.startedManager()

		h.waitUntil(10 * time.Minute)

		h.expectRequests("validate 0s", "check-out 0s", "validate 10m0s", "check-out 10m0s")
	})
}

func TestRefreshWithoutANetworkIsTriedAgainWhenTheFileExpires(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: testLicenseFile{issued: "2027-01-14T08:00:00Z", expiry: soonText}.build()})
		h.transport.goOffline()
		manager := h.startedManager()

		h.waitUntil(soon)
		h.expectKind(manager, StateLicensed)
		h.waitUntil(soon + time.Second)

		h.expectUnverified(manager, ErrLicenseFileExpired)
	})
}

func TestLapsedLeaseIsClaimedAgainAndTheProcessIsSpawnedAgain(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.saveTracked()
		manager := h.startedManager()
		h.waitUntil(time.Minute)
		h.transport.set("processes/heartbeat", leaseEndedBody)

		h.waitUntil(5 * time.Minute)

		h.expectKind(manager, StateLicensed)
		h.expectRequests("heartbeat 0s", "processes/spawn 0s", "validate 0s", "check-out 0s",
			"processes/heartbeat 4m30s", "claim 4m30s", "processes/spawn 4m30s")
	})
}

func TestHeartbeatAfterALapsedLeaseClaimsAgain(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.saveTracked()
		h.transport.set("heartbeat", leaseEndedBody)

		manager := h.startedManager()

		h.expectKind(manager, StateLicensed)
		h.expectPaths("heartbeat", "claim", "processes/spawn")
	})
}

func TestLapsedLeaseAfterAnEarlierNetworkFailureIsClaimedAndSpawnedImmediately(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.saveTracked()
		h.startedManager()
		h.waitUntil(time.Minute)
		h.transport.set("processes/heartbeat", "")
		h.waitUntil(5 * time.Minute)
		h.transport.set("processes/heartbeat", leaseEndedBody)

		h.waitUntil(6 * time.Minute)

		h.expectRequests("heartbeat 0s", "processes/spawn 0s", "validate 0s", "check-out 0s",
			"processes/heartbeat 4m30s", "processes/heartbeat 5m45s", "claim 5m45s", "processes/spawn 5m45s")
	})
}

// The device has no slot until the claim succeeds. A spawn without a slot must not look like a refusal.
func TestFailedClaimAfterALapsedLeaseIsTriedAgain(t *testing.T) {
	for name, fail := range map[string]func(*routingTransport){
		"no network":         func(r *routingTransport) { r.set("claim", "") },
		"too many requests":  func(r *routingTransport) { r.limit("claim", "900") },
		"an invalid message": func(r *routingTransport) { r.set("claim", "{}") },
	} {
		t.Run(name, func(t *testing.T) {
			runScheduleTest(t, func(h *managerTest) {
				h.saveTracked()
				manager := h.startedManager()
				h.waitUntil(time.Minute)
				for _, path := range []string{"heartbeat", "processes/heartbeat", "processes/spawn"} {
					h.transport.set(path, leaseEndedBody)
				}
				fail(h.transport)

				h.waitUntil(10 * time.Minute)
				h.expectUnverified(manager, manager.State().Err)
				if h.stored().LicenseFile == "" {
					t.Error("The license file was removed.")
				}

				h.transport.set("claim", validBody)
				h.transport.set("processes/spawn", spawnedBody)
				h.waitUntil(4*time.Minute + 30*time.Second + 15*time.Minute)

				h.expectKind(manager, StateLicensed)
				h.expectRequests("heartbeat 0s", "processes/spawn 0s", "validate 0s", "check-out 0s",
					"processes/heartbeat 4m30s", "claim 4m30s", "heartbeat 19m30s", "claim 19m30s", "processes/spawn 19m30s")
			})
		})
	}
}

func TestFailedClaimAfterAHeartbeatSendsNoSecondClaimBeforeTheRetry(t *testing.T) {
	for name, test := range map[string]struct {
		fail    func(*routingTransport)
		retryAt time.Duration
	}{
		"no network":        {fail: func(r *routingTransport) { r.set("claim", "") }, retryAt: 15 * time.Minute},
		"too many requests": {fail: func(r *routingTransport) { r.limit("claim", "1800") }, retryAt: 30 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			runScheduleTest(t, func(h *managerTest) {
				h.algorithm = ""
				h.save(storedLicense{HeartbeatSeconds: 3600, ProcessHeartbeatSeconds: 300})
				for _, path := range []string{"heartbeat", "processes/heartbeat", "processes/spawn"} {
					h.transport.set(path, leaseEndedBody)
				}
				test.fail(h.transport)
				manager := h.startedManager()
				h.waitUntil(14 * time.Minute)
				h.expectKind(manager, StateUnverified)
				h.expectRequests("validate 0s", "heartbeat 0s", "claim 0s")

				h.transport.set("claim", validBody)
				h.transport.set("processes/spawn", spawnedBody)
				h.waitUntil(test.retryAt)

				h.expectKind(manager, StateLicensed)
				at := " " + test.retryAt.String()
				h.expectRequests("validate 0s", "heartbeat 0s", "claim 0s", "heartbeat"+at, "claim"+at, "processes/spawn"+at)
			})
		})
	}
}

// The process heartbeat is due before the next try of the claim, and Seatify asked the manager to wait.
func TestFailedClaimOfARunningProcessSendsNoProcessRequestBeforeTheRetry(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.algorithm = ""
		h.save(storedLicense{HeartbeatSeconds: 3600, ProcessHeartbeatSeconds: 300})
		h.startedManager()
		h.waitUntil(58*time.Minute + 45*time.Second)
		sent := len(h.transport.sentPaths())
		for _, path := range []string{"heartbeat", "processes/heartbeat", "processes/spawn"} {
			h.transport.set(path, leaseEndedBody)
		}
		h.transport.limit("claim", "1800")

		h.waitUntil(80 * time.Minute)

		if paths := h.transport.sentPaths()[sent:]; !slices.Equal(paths, []string{"heartbeat", "claim"}) {
			t.Errorf("The requests are %v.", paths)
		}
	})
}

func TestValidationAfterALapsedLeaseClaimsAgain(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.save(storedLicense{HeartbeatSeconds: 3600, ProcessHeartbeatSeconds: 300})
		h.transport.set("validate", leaseEndedBody)

		h.expectKind(h.startedManager(), StateLicensed)

		h.expectPaths("validate", "claim", "check-out", "processes/spawn")
	})
}

func TestNotClaimedWithoutHeartbeatsIsNotClaimedAgain(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{})
		h.transport.set("validate", refusedBody(ReasonNotClaimed))
		manager := h.startedManager()

		h.waitUntil(6 * day)

		h.expectRefused(manager, ReasonNotClaimed)
		h.expectPaths("validate")
	})
}

func TestRefusedHeartbeatIsARefusal(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.saveTracked()
		h.transport.set("heartbeat", suspendedBody)

		h.expectRefused(h.startedManager(), ReasonSuspended)

		h.expectPaths("heartbeat")
		if h.stored().LicenseFile != "" {
			t.Error("The license file is still stored.")
		}
	})
}

func TestHeartbeatNotRequiredStopsTheHeartbeats(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.saveTracked()
		h.transport.set("heartbeat", refusedBody(ReasonHeartbeatNotRequired))
		manager := h.startedManager()

		h.waitUntil(5 * time.Hour)

		h.expectKind(manager, StateLicensed)
		h.expectPaths("heartbeat", "validate", "check-out")
		if stored := h.stored(); stored.HeartbeatSeconds != 0 || stored.ProcessHeartbeatSeconds != 0 {
			t.Errorf("The stored license is %+v.", stored)
		}
	})
}

func TestProcessLimitIsTriedAgainAfterTheRetryInterval(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.retryInterval = 10 * time.Minute
		h.saveTracked()
		h.transport.set("processes/spawn", processLimitReachedBody)
		manager := h.startedManager()
		h.waitUntil(9 * time.Minute)
		h.expectRefused(manager, ReasonProcessLimitReached)
		if h.stored().LicenseFile == "" {
			t.Error("The license file was removed.")
		}

		h.transport.set("processes/spawn", spawnedBody)
		h.waitUntil(10 * time.Minute)

		h.expectKind(manager, StateLicensed)
		h.expectRequests("heartbeat 0s", "processes/spawn 0s", "validate 0s", "check-out 0s", "processes/spawn 10m0s")
	})
}

func TestRefreshSpawnsAgainAfterTheProcessLimit(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.saveTracked()
		h.transport.set("processes/spawn", processLimitReachedBody)
		manager := h.startedManager()
		h.waitUntil(time.Minute)
		h.transport.set("processes/spawn", spawnedBody)

		h.expectNoError(manager.Refresh(h.t.Context()))

		h.expectKind(manager, StateLicensed)
	})
}

func TestProcessThatWasNotSpawnedIsSpawnedAgain(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.algorithm = ""
		h.transport.set("validate", processOnlyBody)
		h.transport.set("processes/spawn", processOnlyBody)
		h.save(storedLicense{ProcessHeartbeatSeconds: 300})
		manager := h.startedManager()
		h.transport.set("processes/heartbeat", strings.Replace(trackedRefusalBody(ReasonProcessNotSpawned), heartbeatRequired, heartbeatNotRequired, 1))

		h.waitUntil(5 * time.Minute)

		h.expectKind(manager, StateLicensed)
		h.expectRequests("validate 0s", "processes/spawn 0s", "processes/heartbeat 4m30s", "processes/spawn 4m30s")
	})
}

func TestNetworkFailureDuringARunKeepsTheLicenseUntilTheLeaseEnds(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.answerOnlyHeartbeats()
		h.save(storedLicense{LicenseFile: checkedOutFile, HeartbeatSeconds: 3600})
		manager := h.startedManager()
		h.waitUntil(time.Minute)
		h.transport.goOffline()

		h.waitUntil(90*time.Minute - time.Second)
		h.expectKind(manager, StateLicensed)
		h.waitUntil(90 * time.Minute)
		h.expectUnverified(manager, ErrNetwork)

		h.transport.set("heartbeat", heartbeatBody)
		h.waitUntil(104 * time.Minute)

		h.expectKind(manager, StateLicensed)
		h.expectRequests("heartbeat 0s", "validate 0s", "check-out 0s",
			"heartbeat 59m0s", "heartbeat 1h14m0s", "heartbeat 1h29m0s", "heartbeat 1h44m0s")
	})
}

func TestStopEndsTheSchedule(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.saveTracked()
		manager := h.startedManager()
		h.waitUntil(time.Minute)

		manager.Stop(h.t.Context())
		h.waitUntil(10 * day)

		h.expectRequests("heartbeat 0s", "processes/spawn 0s", "validate 0s", "check-out 0s", "release 1m0s")
		h.expectKind(manager, StateLicensed)
	})
}

// The test has no wait between the two calls, because a short program has none.
func TestStopRightAfterAStartLetsTheValidationFinish(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		h.transport.set("validate", suspendedBody)
		h.transport.delays["validate"] = time.Second

		manager := h.startedManager()
		manager.Stop(h.t.Context())

		h.expectRefused(manager, ReasonSuspended)
	})
}

func TestStopDuringAHeartbeatThatTakesTooLongKeepsTheState(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.algorithm = ""
		h.answerOnlyHeartbeats()
		h.save(storedLicense{HeartbeatSeconds: 3600})
		manager := h.startedManager()
		h.transport.delays["heartbeat"] = time.Hour
		h.waitUntil(91 * time.Minute)

		start := time.Now()
		manager.Stop(h.t.Context())

		if waited := time.Since(start); waited != 2*time.Second {
			t.Errorf("The stop waited for %v.", waited)
		}
		h.expectKind(manager, StateLicensed)
	})
}

func TestStopDuringACallOfTheApplicationStillEndsTheSchedule(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.transport.delays["claim"] = time.Minute
		manager := h.manager()
		activated := make(chan error)
		go func() {
			activated <- manager.Activate(context.Background(), ActivateRequest{LicenseKey: testLicenseKey})
		}()
		synctest.Wait()

		start := time.Now()
		manager.Stop(h.t.Context())
		if waited := time.Since(start); waited != 3*time.Second {
			t.Errorf("The stop waited for %v.", waited)
		}
		h.expectNoError(<-activated)
		h.waitUntil(10 * day)

		h.expectPaths("claim", "check-out", "processes/spawn")
	})
}

func TestStartAfterStopRunsTheScheduleAgain(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.algorithm = ""
		h.answerOnlyHeartbeats()
		h.save(storedLicense{HeartbeatSeconds: 3600})
		manager := h.startedManager()
		manager.Stop(h.t.Context())
		h.transport.set("validate", strings.Replace(leaseEndedBody, processesTracked, processesNotTracked, 1))

		manager.Start(h.t.Context())
		h.waitUntil(time.Hour)

		h.expectKind(manager, StateLicensed)
		h.expectRequests("validate 0s", "heartbeat 0s", "release 0s", "validate 0s", "claim 0s", "heartbeat 59m0s")
	})
}

func TestRefreshAfterStopDoesNotRunTheSchedule(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.algorithm = ""
		h.save(storedLicense{})
		manager := h.startedManager()
		manager.Stop(h.t.Context())

		h.expectNoError(manager.Refresh(h.t.Context()))
		h.waitUntil(30 * day)

		h.expectPaths("validate", "validate")
	})
}

func TestForgetEndsTheWorkOfTheForgottenLicense(t *testing.T) {
	runScheduleTest(t, func(h *managerTest) {
		h.saveTracked()
		manager := h.startedManager()
		h.waitUntil(time.Minute)

		h.expectNoError(manager.Forget(h.t.Context()))
		h.waitUntil(30 * day)

		h.expectKind(manager, StateUnlicensed)
		h.expectPaths("heartbeat", "processes/spawn", "validate", "check-out")
	})
}

// This test uses the real clock and several goroutines, so the race detector sees the schedule.
func TestCallsAndTheScheduleRunAtTheSameTime(t *testing.T) {
	server := newTestServer("")
	server.changeSigning = func(s *signing) { s.date = time.Now() }
	var mu sync.Mutex
	config := newTestManagerConfig()
	config.StoreDir = filepath.Join(t.TempDir(), "service")
	config.DeviceIdentity = testDevice
	config.RefreshInterval = time.Millisecond
	config.RetryInterval = time.Millisecond
	config.HTTPClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		server.body = strings.ReplaceAll(untrackedValidBody, heartbeatNotRequired, `"heartbeat":{"required":true,"interval_seconds":1,"grace_seconds":1}`)
		if strings.HasSuffix(req.URL.Path, "release") {
			server.body = releasedBody
		}
		return server.answer(req)
	})}
	manager, err := NewLicenseManager(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Activate(t.Context(), ActivateRequest{LicenseKey: testLicenseKey}); err != nil {
		t.Fatal(err)
	}

	var calls sync.WaitGroup
	for range 4 {
		calls.Go(func() {
			for end := time.Now().Add(2500 * time.Millisecond); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				_ = manager.Refresh(t.Context())
				if !manager.State().GrantsAccess() {
					t.Errorf("The state is %+v.", manager.State())
				}
				manager.StoredLicenseKey()
				manager.TrialStartPending()
			}
		})
	}
	calls.Wait()
	manager.Stop(t.Context())
}
