package seatify

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

var (
	// This file has no process settings, as a file from an older License API.
	checkedOutFile  = testLicenseFile{}.build()
	processesFile   = testLicenseFile{processHeartbeat: `{"tracked":true,"interval_seconds":300,"grace_seconds":120}`}.build()
	noProcessesFile = testLicenseFile{processHeartbeat: `{"tracked":false,"interval_seconds":null,"grace_seconds":null}`}.build()
)

func newTestManagerConfig() LicenseManagerConfig {
	config := newTestServer("").config()
	return LicenseManagerConfig{
		ProductID:      "prod000000000001",
		PublishableKey: config.PublishableKey,
		SigningKeyID:   config.SigningKeyID,
		SigningKeys:    config.SigningKeys,
	}
}

func TestManagerConfigIsChecked(t *testing.T) {
	for name, test := range map[string]struct {
		change   func(*LicenseManagerConfig)
		expected error
	}{
		"no product ID":        {change: func(c *LicenseManagerConfig) { c.ProductID = "" }},
		"an unknown algorithm": {change: func(c *LicenseManagerConfig) { c.LicenseFileAlgorithm = "none" }},
		"a negative interval":  {change: func(c *LicenseManagerConfig) { c.RetryInterval = -time.Second }},
		"an unknown key ID":    {change: func(c *LicenseManagerConfig) { c.SigningKeyID = "other" }, expected: ErrInvalidSigningKey},
	} {
		t.Run(name, func(t *testing.T) {
			config := newTestManagerConfig()
			test.change(&config)

			manager, err := NewLicenseManager(config)
			if manager != nil || err == nil || test.expected != nil && !errors.Is(err, test.expected) {
				t.Errorf("The error is %v.", err)
			}
		})
	}
}

func TestDefaultClientOfTheManagerStopsWaitingAfterFifteenSeconds(t *testing.T) {
	manager, err := NewLicenseManager(newTestManagerConfig())
	if err != nil {
		t.Fatal(err)
	}
	if manager.client.httpClient.Timeout != 15*time.Second {
		t.Errorf("The time limit is %v.", manager.client.httpClient.Timeout)
	}
}

func TestStateIsLoadingBeforeStart(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.expectKind(h.manager(), StateLoading)
	})
}

func TestStartWithoutAStoredLicenseIsUnlicensed(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.expectKind(h.startedManager(), StateUnlicensed)
		h.expectPaths()
	})
}

func TestStartUsesAValidStoredFileWithoutTheNetwork(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		h.transport.delays["validate"] = time.Second
		h.transport.goOffline()
		h.clock.set(testNow.Add(day))

		license := h.expectKind(h.startedManager(), StateLicensed).License

		if license.LicenseKey != testLicenseKey || *license.User != *testUser || license.Name != "ATLAS Perpetual Desktop #0016" {
			t.Errorf("The license is %+v.", license)
		}
		if len(license.Entitlements) != 2 || license.Entitlements[0].Code != "API_ACCESS" {
			t.Errorf("The entitlements are %v.", license.Entitlements)
		}
		h.expectTime(&license.VerifiedAt, testNow)
		h.expectTime(license.LicenseFileExpiresAt, fileExpiresAt)
		seen := h.stored().LatestSeenAt
		h.expectTime(&seen, testNow.Add(day))
	})
}

func TestStartFromAValidFileValidatesInTheBackground(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		h.transport.set("validate", suspendedBody)
		h.transport.delays["validate"] = time.Second

		manager := h.startedManager()

		h.expectKind(manager, StateLicensed)
		time.Sleep(2 * time.Second)
		synctest.Wait()
		h.expectRefused(manager, ReasonSuspended)
		h.expectPaths("validate")
		if h.stored().LicenseFile != "" {
			t.Error("The license file is still stored.")
		}
	})
}

func TestRefusalHasTheLicenseOfTheAnswer(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{})
		h.transport.set("validate", suspendedBody)

		license := h.expectRefused(h.startedManager(), ReasonSuspended).License

		if license == nil || license.ID != "lic00000000000001" || license.Status != StatusSuspended ||
			license.LicenseKey != testLicenseKey || *license.User != *testUser || license.LicenseFileExpiresAt != nil {
			t.Fatalf("The license is %+v.", license)
		}
		h.expectTime(&license.VerifiedAt, testNow)
	})
}

func TestRefusalWithoutALicenseHasNoLicense(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{})
		h.transport.set("validate", licenseNotFoundBody)

		if state := h.expectRefused(h.startedManager(), ReasonLicenseNotFound); state.License != nil {
			t.Errorf("The license is %+v.", state.License)
		}
	})
}

func TestStartWithoutANetworkShowsTheStoredRefusal(t *testing.T) {
	for name, body := range map[string]string{"suspended": suspendedBody, "not found": licenseNotFoundBody, "trial ended": trialEndedBody} {
		t.Run(name, func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				h.save(storedLicense{LicenseFile: checkedOutFile})
				h.transport.set("validate", body)
				online := h.startedManager()
				synctest.Wait()
				if online.State().GrantsAccess() || h.stored().LicenseFile != "" {
					t.Fatalf("The state is %+v.", online.State())
				}

				h.transport.goOffline()
				offline := h.startedManager()

				if !reflect.DeepEqual(offline.State(), online.State()) {
					t.Errorf("The state is %+v.", offline.State())
				}
			})
		})
	}
}

func TestValidAnswerRemovesTheStoredRefusal(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{})
		h.transport.set("validate", suspendedBody)
		manager := h.startedManager()
		if h.stored().Refusal == nil {
			t.Fatal("No refusal is stored.")
		}

		h.transport.set("validate", untrackedValidBody)
		h.expectNoError(manager.Refresh(h.t.Context()))

		h.expectKind(manager, StateLicensed)
		if h.stored().Refusal != nil {
			t.Error("The refusal is still stored.")
		}
	})
}

func TestProcessLimitIsNotStoredAndKeepsTheFile(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile, ProcessHeartbeatSeconds: 300})
		h.transport.set("validate", processOnlyBody)
		h.transport.set("processes/spawn", processLimitReachedBody)
		manager := h.manager()
		ctx, cancel := context.WithCancel(h.t.Context())
		updates := manager.Updates(ctx)

		manager.Start(h.t.Context())
		synctest.Wait()

		h.expectRefused(manager, ReasonProcessLimitReached)
		if stored := h.stored(); stored.Refusal != nil || stored.LicenseFile == "" {
			t.Errorf("The stored license is %+v.", stored)
		}

		go func() {
			synctest.Wait()
			cancel()
		}()
		for state := range updates {
			if state.GrantsAccess() {
				t.Errorf("A copy over the limit had the state %+v.", state)
			}
		}
	})
}

func TestStartWithoutAnAlgorithmValidatesOnline(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{})
		h.algorithm = ""

		license := h.expectKind(h.startedManager(), StateLicensed).License

		h.expectPaths("validate")
		h.expectTime(&license.VerifiedAt, testNow)
		if license.Name != "CIRRUS Team Floating Devices #0007" || license.LicenseFileExpiresAt != nil {
			t.Errorf("The license is %+v.", license)
		}
	})
}

func TestStartWithoutANetworkAndWithoutAFileIsUnverified(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{})
		h.transport.goOffline()

		h.expectUnverified(h.startedManager(), ErrNetwork)
	})
}

func TestStartWithAContextThatEndsIsUnverified(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{})
		h.transport.delays["validate"] = time.Minute
		ctx, cancel := context.WithTimeout(h.t.Context(), 3*time.Second)
		defer cancel()
		manager := h.manager()

		manager.Start(ctx)

		h.expectUnverified(manager, ErrNetwork)
		h.expectUnverified(manager, context.DeadlineExceeded)
	})
}

func TestStartWithoutANetworkAndWithAnExpiredFileIsUnverified(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		h.transport.goOffline()
		h.clock.set(fileExpiresAt.Add(time.Second))

		h.expectUnverified(h.startedManager(), ErrLicenseFileExpired)
	})
}

func TestStartWithoutANetworkAfterTheClockMovedBackIsUnverified(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile, LatestSeenAt: testNow.Add(7 * day)})
		h.transport.goOffline()

		h.expectUnverified(h.startedManager(), ErrClockMovedBack)
	})
}

func TestStartWithAnExpiredFileStoresANewFile(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		h.clock.set(fileExpiresAt.Add(time.Second))
		newFile := testLicenseFile{issued: "2027-02-14T08:00:00Z", expiry: "2027-03-16T08:00:00Z"}.build()
		h.transport.set("check-out", checkOutBody(newFile))

		license := h.expectKind(h.startedManager(), StateLicensed).License

		h.expectPaths("validate", "check-out")
		h.expectTime(license.LicenseFileExpiresAt, time.Date(2027, 3, 16, 8, 0, 0, 0, time.UTC))
		if h.stored().LicenseFile != newFile {
			t.Error("The new file is not stored.")
		}
	})
}

func TestStartWithoutANetworkAndWithAnExpiredLicenseIsRefused(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: testLicenseFile{licenseExpiresAt: "2027-01-01T00:00:00Z"}.build()})
		h.transport.goOffline()

		h.expectRefused(h.startedManager(), ReasonExpired)
	})
}

func TestDamagedStoredFileIsRemoved(t *testing.T) {
	for name, checkOut := range map[string]string{"the policy gives no file": checkOutNotEnabledBody, "the check-out fails": ""} {
		t.Run(name, func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				h.save(storedLicense{LicenseFile: testLicenseFile{isDamaged: true}.build()})
				h.transport.set("check-out", checkOut)

				if license := h.expectKind(h.startedManager(), StateLicensed).License; license.LicenseFileExpiresAt != nil {
					t.Errorf("The license file expires at %v.", license.LicenseFileExpiresAt)
				}
				if h.stored().LicenseFile != "" {
					t.Error("The damaged file is still stored.")
				}
			})
		})
	}
}

func TestDamagedStoredFileGrantsNoAccessWithoutANetwork(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: testLicenseFile{isDamaged: true}.build()})
		h.transport.goOffline()

		h.expectUnverified(h.startedManager(), ErrNetwork)
		if h.stored().LicenseFile != "" {
			t.Error("The damaged file is still stored.")
		}
	})
}

func TestStoreThatCannotBeReadIsItsOwnState(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		h.store.loadErr = errStoreFails
		manager := h.startedManager()

		err := h.expectKind(manager, StateStorageUnavailable).Err
		h.expectError(err, ErrStorageUnavailable)
		h.expectError(err, errStoreFails)

		h.store.loadErr = nil
		manager.Start(h.t.Context())
		h.expectKind(manager, StateLicensed)
	})
}

func TestActivationStoresTheKeyTheUserAndTheFile(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		manager := h.manager()

		h.expectNoError(manager.Activate(h.t.Context(), ActivateRequest{LicenseKey: "  atlas-7ab34-bamj7-sb9h4-qxjtt\n", User: testUser}))

		license := h.expectKind(manager, StateLicensed).License
		h.expectPaths("claim", "check-out")
		if !slices.Equal(h.transport.keys, []string{testLicenseKey, testLicenseKey}) {
			t.Errorf("The sent keys are %v.", h.transport.keys)
		}
		h.expectTime(&license.VerifiedAt, testNow)
		h.expectTime(license.LicenseFileExpiresAt, fileExpiresAt)
		if license.LicenseKey != testLicenseKey || *license.User != *testUser {
			t.Errorf("The license is %+v.", license)
		}
		stored := h.stored()
		expected := storedLicense{Version: 1, LicenseKey: testLicenseKey, User: testUser, LatestSeenAt: testNow, LicenseFile: checkedOutFile, unknownFields: stored.unknownFields}
		if !reflect.DeepEqual(stored, expected) || len(stored.unknownFields) != 0 {
			t.Errorf("The stored license is %+v.", stored)
		}
	})
}

func TestActivationOpensAnEncryptedFileForThisDevice(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.algorithm = LicenseFileEncrypted
		file := testLicenseFile{algorithm: LicenseFileEncrypted, fingerprint: testDevice.Fingerprint}.build()
		h.transport.set("check-out", checkOutBody(file))
		manager := h.manager()

		h.expectNoError(manager.Activate(h.t.Context(), ActivateRequest{LicenseKey: testLicenseKey}))

		h.expectTime(h.expectKind(manager, StateLicensed).License.LicenseFileExpiresAt, fileExpiresAt)
		if h.stored().LicenseFile != file {
			t.Error("The file is not stored.")
		}
	})
}

func TestFailedActivationKeepsTheStateAndStoresNoLicense(t *testing.T) {
	for name, test := range map[string]struct {
		change   func(h *managerTest)
		expected error
	}{
		"the claim is refused":     {change: func(h *managerTest) { h.transport.set("claim", suspendedBody) }, expected: ErrLicenseRefused},
		"the check-out is refused": {change: func(h *managerTest) { h.transport.set("check-out", checkOutSuspendedBody) }, expected: ErrLicenseRefused},
		"the algorithm is wrong":   {change: func(h *managerTest) { h.algorithm = LicenseFileEncrypted }, expected: ErrInvalidLicenseFile},
		"there is no network":      {change: func(h *managerTest) { h.transport.goOffline() }, expected: ErrNetwork},
		"the store fails":          {change: func(h *managerTest) { h.store.saveErr = errStoreFails }, expected: ErrStorageUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				test.change(h)
				manager := h.startedManager()

				err := manager.Activate(h.t.Context(), ActivateRequest{LicenseKey: testLicenseKey})

				h.expectError(err, test.expected)
				h.expectKind(manager, StateUnlicensed)
				h.expectNothingStored()
				if manager.LastError() != nil {
					t.Errorf("The last error is %v.", manager.LastError())
				}
			})
		})
	}
}

func TestActivationWithoutOfflineValidationStoresNoFile(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.transport.set("check-out", checkOutNotEnabledBody)
		manager := h.manager()

		h.expectNoError(manager.Activate(h.t.Context(), ActivateRequest{LicenseKey: testLicenseKey}))

		if license := h.expectKind(manager, StateLicensed).License; license.LicenseFileExpiresAt != nil || h.stored().LicenseFile != "" {
			t.Errorf("The license is %+v.", license)
		}
	})
}

func TestManagerWithoutAnAlgorithmChecksOutNoFile(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.algorithm = ""
		manager := h.manager()

		h.expectNoError(manager.Activate(h.t.Context(), ActivateRequest{LicenseKey: testLicenseKey}))

		h.expectKind(manager, StateLicensed)
		h.expectPaths("claim")
	})
}

func TestActivationWhoseCheckOutFailsStoresTheLicenseWithoutAFile(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.transport.set("check-out", "")
		manager := h.manager()

		h.expectNoError(manager.Activate(h.t.Context(), ActivateRequest{LicenseKey: testLicenseKey}))

		if license := h.expectKind(manager, StateLicensed).License; license.LicenseFileExpiresAt != nil || h.stored().LicenseFile != "" {
			t.Errorf("The license is %+v.", license)
		}
	})
}

func TestEveryRefusalRemovesTheFileAndKeepsTheKey(t *testing.T) {
	for reason, body := range map[LicenseReason]string{
		ReasonSuspended:       suspendedBody,
		ReasonLicenseNotFound: licenseNotFoundBody,
		ReasonNotClaimed:      refusedBody(ReasonNotClaimed),
		ReasonDeviceRequired:  refusedBody(ReasonDeviceRequired),
		"new_reason":          refusedBody("new_reason"),
	} {
		t.Run(string(reason), func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				h.save(storedLicense{LicenseFile: checkedOutFile})
				manager := h.startedManager()
				synctest.Wait()
				h.transport.set("validate", body)

				h.expectNoError(manager.Refresh(h.t.Context()))

				h.expectRefused(manager, reason)
				if stored := h.stored(); stored.LicenseKey != testLicenseKey || stored.LicenseFile != "" {
					t.Errorf("The stored license is %+v.", stored)
				}

				h.transport.goOffline()
				manager.Start(h.t.Context())
				h.expectRefused(manager, reason)
			})
		})
	}
}

func TestRefreshWithoutANetworkKeepsTheLicenseOfTheFile(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		manager := h.startedManager()
		synctest.Wait()
		h.transport.goOffline()

		h.expectError(manager.Refresh(h.t.Context()), ErrNetwork)

		license := h.expectKind(manager, StateLicensed).License
		h.expectTime(&license.VerifiedAt, testNow)
	})
}

func TestRefreshWithoutANetworkAndWithoutAFileIsUnverified(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{})
		h.algorithm = ""
		manager := h.startedManager()
		h.expectKind(manager, StateLicensed)
		h.transport.goOffline()

		h.expectError(manager.Refresh(h.t.Context()), ErrNetwork)

		h.expectUnverified(manager, ErrNetwork)
	})
}

func TestAnswerWithoutAValidSignatureIsHandledLikeANetworkError(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		h.transport.set("validate", suspendedBody)
		h.transport.server.changeAnswer = func(answer *signedAnswer) { answer.header.Del("Seatify-Signature") }
		manager := h.startedManager()

		h.expectError(manager.Refresh(h.t.Context()), ErrInvalidSignature)

		h.expectKind(manager, StateLicensed)
		if h.stored().LicenseFile != checkedOutFile {
			t.Error("The license file was removed.")
		}
	})
}

func TestRefreshWithAFailedCheckOutKeepsTheOldFile(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		h.transport.set("check-out", "")
		manager := h.startedManager()

		h.expectNoError(manager.Refresh(h.t.Context()))

		h.expectTime(h.expectKind(manager, StateLicensed).License.LicenseFileExpiresAt, fileExpiresAt)
		if h.stored().LicenseFile != checkedOutFile {
			t.Error("The old file is not stored.")
		}
	})
}

func TestCallsWithoutAStoredLicenseSendNoRequest(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		manager := h.manager()

		h.expectNoError(manager.Refresh(h.t.Context()))
		h.expectNoError(manager.Release(h.t.Context()))
		manager.Stop(h.t.Context())

		h.expectPaths()
	})
}

func TestRefreshThatCannotBeStoredIsItsOwnState(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		manager := h.startedManager()
		synctest.Wait()
		h.store.saveErr = errStoreFails

		h.expectError(manager.Refresh(h.t.Context()), ErrStorageUnavailable)

		h.expectError(h.expectKind(manager, StateStorageUnavailable).Err, errStoreFails)
		if manager.StoredLicenseKey() != "" || manager.StoredUser() != nil {
			t.Errorf("The stored key is %q.", manager.StoredLicenseKey())
		}
	})
}

func TestSignedDateSetsTheLatestSeenTime(t *testing.T) {
	for _, offset := range []time.Duration{time.Hour, -time.Hour} {
		runManagerTest(t, func(h *managerTest) {
			h.save(storedLicense{LatestSeenAt: testNow.Add(offset)})

			h.startedManager()

			seen := h.stored().LatestSeenAt
			h.expectTime(&seen, testNow)
		})
	}
}

func TestClockSetToTheLatestSeenTimeBeforeEachStartStillUsesUpTheFile(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		h.transport.goOffline()

		for range 3 {
			h.clock.set(h.stored().LatestSeenAt)
			manager := h.startedManager()
			h.expectKind(manager, StateLicensed)
			h.clock.advance(11 * day)
			manager.Stop(h.t.Context())
		}

		h.clock.set(h.stored().LatestSeenAt)
		h.expectUnverified(h.startedManager(), ErrLicenseFileExpired)
	})
}

func TestStartWithTheClockOfAnEarlierStartIsUnverified(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		h.transport.goOffline()
		first := h.startedManager()
		h.clock.advance(2 * time.Hour)
		first.Stop(h.t.Context())

		h.clock.set(testNow)

		h.expectUnverified(h.startedManager(), ErrClockMovedBack)
	})
}

func TestClockSetBackDuringARunDoesNotMoveTheTimeBack(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		h.transport.goOffline()
		manager := h.startedManager()

		h.clock.advance(10 * time.Minute)
		h.clock.set(testNow.Add(-day))
		manager.Stop(h.t.Context())

		seen := h.stored().LatestSeenAt
		h.expectTime(&seen, testNow.Add(10*time.Minute))
	})
}

func TestUpdatesStartWithTheCurrentStateAndGiveEachNewState(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{})
		h.algorithm = ""
		manager := h.manager()
		ctx, cancel := context.WithCancel(h.t.Context())
		updates := manager.Updates(ctx)

		manager.Start(h.t.Context())
		h.expectNoError(manager.Refresh(h.t.Context()))
		h.expectNoError(manager.Release(h.t.Context()))

		for _, expected := range []StateKind{StateLoading, StateLicensed, StateUnlicensed} {
			if state := <-updates; state.Kind != expected {
				t.Errorf("The state is %+v.", state)
			}
		}

		cancel()
		if state, open := <-updates; open {
			t.Errorf("The channel gave %+v after its end.", state)
		}
		synctest.Wait()
		if len(manager.listeners) != 0 {
			t.Error("The listener was not removed.")
		}
	})
}

func TestReleaseRemovesTheStoredLicense(t *testing.T) {
	for name, body := range map[string]string{
		"released":            releasedBody,
		"not claimed":         `{"released":false,"reason":"not_claimed"}`,
		"license not found":   `{"released":false,"reason":"license_not_found"}`,
		"release not allowed": `{"released":false,"reason":"release_not_allowed"}`,
	} {
		t.Run(name, func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				h.save(storedLicense{LicenseFile: checkedOutFile})
				h.transport.set("release", body)
				manager := h.startedManager()

				h.expectNoError(manager.Release(h.t.Context()))

				h.expectKind(manager, StateUnlicensed)
				h.expectNothingStored()
			})
		})
	}
}

func TestFailedReleaseKeepsTheLicense(t *testing.T) {
	for name, test := range map[string]struct {
		body     string
		expected error
	}{
		"refused":    {body: `{"released":false,"reason":"product_mismatch"}`, expected: ErrLicenseRefused},
		"no network": {expected: ErrNetwork},
	} {
		t.Run(name, func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				h.save(storedLicense{LicenseFile: checkedOutFile})
				h.transport.set("release", test.body)
				manager := h.startedManager()

				h.expectError(manager.Release(h.t.Context()), test.expected)

				h.expectKind(manager, StateLicensed)
				if h.stored().LicenseKey != testLicenseKey {
					t.Error("The license is not stored.")
				}
			})
		})
	}
}

func TestRefusedReleaseSetsTheLatestSeenTime(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.algorithm = ""
		h.save(storedLicense{LatestSeenAt: testNow.Add(24 * time.Hour)})
		h.transport.set("validate", "")
		h.transport.set("release", `{"released":false,"reason":"product_mismatch"}`)
		manager := h.startedManager()

		h.expectError(manager.Release(h.t.Context()), ErrLicenseRefused)

		if latestSeenAt := h.stored().LatestSeenAt; !latestSeenAt.Equal(testNow) {
			t.Errorf("The latest seen time is %v.", latestSeenAt)
		}
	})
}

func TestTrialStartStoresTheKeyTheUserAndTheFile(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		file := testLicenseFile{licenseExpiresAt: trialExpiresAtText, trial: true}.build()
		h.transport.set("start-trial", trialStartBody(trialValidBody))
		h.transport.set("check-out", checkOutBody(file))
		manager := h.manager()

		h.expectNoError(manager.StartTrial(h.t.Context(), ManagedTrialRequest{User: testUser}))

		license := h.expectKind(manager, StateTrial).License
		h.expectPaths("start-trial", "check-out")
		h.expectTime(license.ExpiresAt, trialExpiresAt)
		h.expectTime(license.LicenseFileExpiresAt, fileExpiresAt)
		if stored := h.stored(); license.LicenseKey != testLicenseKey || *stored.User != *testUser || !stored.Trial || stored.LicenseFile != file {
			t.Errorf("The stored license is %+v.", stored)
		}
	})
}

func TestSecondTrialStartKeepsTheStoredUser(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{Trial: true})
		h.transport.set("start-trial", trialStartBody(trialValidBody))
		manager := h.manager()

		h.expectNoError(manager.StartTrial(h.t.Context(), ManagedTrialRequest{}))

		if license := h.expectKind(manager, StateTrial).License; license.User == nil || *license.User != *testUser {
			t.Errorf("The user is %v.", license.User)
		}
		if h.stored().User == nil {
			t.Error("The user is not stored.")
		}
	})
}

func TestEndedTrialStoresTheKeyWithoutAFile(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.transport.set("start-trial", trialStartBody(trialEndedBody))
		manager := h.manager()

		h.expectNoError(manager.StartTrial(h.t.Context(), ManagedTrialRequest{User: testUser}))

		license := h.expectKind(manager, StateTrialEnded).License
		h.expectPaths("start-trial")
		h.expectTime(license.ExpiresAt, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
		if license.Status != StatusExpired || !license.Expired || license.LicenseFileExpiresAt != nil {
			t.Errorf("The license is %+v.", license)
		}
		if stored := h.stored(); stored.LicenseKey != testLicenseKey || stored.LicenseFile != "" || !stored.Trial {
			t.Errorf("The stored license is %+v.", stored)
		}
	})
}

func TestSuspendedTrialStoresTheKeyAndIsRefused(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.transport.set("start-trial", trialStartBody(trialSuspendedBody))
		manager := h.manager()

		h.expectNoError(manager.StartTrial(h.t.Context(), ManagedTrialRequest{}))

		h.expectRefused(manager, ReasonSuspended)
		h.expectPaths("start-trial")
		if h.stored().LicenseKey != testLicenseKey {
			t.Error("The key is not stored.")
		}
	})
}

func TestRefusedTrialStartStoresNoLicense(t *testing.T) {
	for _, reason := range []LicenseReason{ReasonTrialNotEnabled, ReasonTrialLimitReached} {
		runManagerTest(t, func(h *managerTest) {
			h.transport.set("start-trial", strings.Replace(trialRefusedBody, string(ReasonTrialNotEnabled), string(reason), 1))
			manager := h.startedManager()

			h.expectRefusalError(manager.StartTrial(h.t.Context(), ManagedTrialRequest{}), reason)

			h.expectKind(manager, StateUnlicensed)
			h.expectNothingStored()
		})
	}
}

func TestTrialStartWithAStoredLicenseThatIsNotATrialFails(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		manager := h.manager()

		h.expectError(manager.StartTrial(h.t.Context(), ManagedTrialRequest{}), ErrLicenseAlreadyStored)

		h.expectPaths()
		h.expectKind(manager, StateLoading)
		if h.stored().LicenseFile != checkedOutFile {
			t.Error("The stored license changed.")
		}
	})
}

func TestStartFromATrialFileIsATrialWithoutTheNetwork(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: testLicenseFile{licenseExpiresAt: trialExpiresAtText, trial: true}.build()})
		h.transport.goOffline()

		h.expectTime(h.expectKind(h.startedManager(), StateTrial).License.ExpiresAt, trialExpiresAt)
		if !h.stored().Trial {
			t.Error("The stored license is not a trial.")
		}
	})
}

func TestStartWithoutANetworkAfterTheEndOfTheTrialIsTrialEnded(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{Trial: true, LicenseFile: testLicenseFile{licenseExpiresAt: trialExpiresAtText, trial: true}.build()})
		h.transport.goOffline()
		h.clock.set(trialExpiresAt.Add(time.Second))

		license := h.expectKind(h.startedManager(), StateTrialEnded).License

		h.expectTime(license.LicenseFileExpiresAt, fileExpiresAt)
		if license.Status != StatusExpired {
			t.Errorf("The status is %s.", license.Status)
		}
	})
}

func TestValidationThatAnswersExpiredEndsTheTrial(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		file := testLicenseFile{licenseExpiresAt: trialExpiresAtText, trial: true}.build()
		h.save(storedLicense{Trial: true, LicenseFile: file})
		h.transport.set("validate", trialValidBody)
		h.transport.set("check-out", checkOutBody(file))
		manager := h.startedManager()
		synctest.Wait()
		h.expectKind(manager, StateTrial)
		h.transport.set("validate", trialEndedBody)

		h.expectNoError(manager.Refresh(h.t.Context()))

		if license := h.expectKind(manager, StateTrialEnded).License; license.LicenseFileExpiresAt != nil {
			t.Errorf("The license file expires at %v.", license.LicenseFileExpiresAt)
		}
		if stored := h.stored(); stored.LicenseKey != testLicenseKey || stored.LicenseFile != "" {
			t.Errorf("The stored license is %+v.", stored)
		}
	})
}

func TestActivationOfAPaidKeyReplacesTheTrial(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{Trial: true})
		manager := h.manager()

		h.expectNoError(manager.Activate(h.t.Context(), ActivateRequest{LicenseKey: testLicenseKey}))

		h.expectKind(manager, StateLicensed)
		if h.stored().Trial {
			t.Error("The stored license is a trial.")
		}
	})
}

func TestActivationOfATrialKeyIsATrial(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.transport.set("claim", trialValidBody)
		manager := h.manager()

		h.expectNoError(manager.Activate(h.t.Context(), ActivateRequest{LicenseKey: testLicenseKey}))

		h.expectKind(manager, StateTrial)
		if !h.stored().Trial {
			t.Error("The stored license is not a trial.")
		}
	})
}

func TestReleaseOfATrialSendsNoRequest(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{Trial: true, LicenseFile: testLicenseFile{licenseExpiresAt: trialExpiresAtText, trial: true}.build()})
		h.transport.goOffline()
		manager := h.startedManager()
		h.expectKind(manager, StateTrial)

		h.expectNoError(manager.Release(h.t.Context()))

		h.expectKind(manager, StateUnlicensed)
		h.expectNothingStored()
		if slices.Contains(h.transport.sentPaths(), "release") {
			t.Error("A release was sent.")
		}
	})
}

func TestImportWithAValidFileIsLicensedAndValidatesInTheBackground(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.transport.delays["validate"] = time.Second
		manager := h.manager()

		h.expectNoError(manager.ImportLicense(h.t.Context(), ImportLicenseRequest{
			LicenseKey: "  atlas-7ab34-bamj7-sb9h4-qxjtt\n", User: testUser, LicenseFile: checkedOutFile,
		}))

		license := h.expectKind(manager, StateLicensed).License
		h.expectTime(&license.VerifiedAt, testNow)
		h.expectTime(license.LicenseFileExpiresAt, fileExpiresAt)
		if stored := h.stored(); license.LicenseKey != testLicenseKey || *stored.User != *testUser || stored.LicenseFile != checkedOutFile || !stored.LatestSeenAt.Equal(testNow) {
			t.Errorf("The stored license is %+v.", stored)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		h.expectPaths("validate", "check-out")
	})
}

func TestImportWithoutANetworkIsLicensed(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.algorithm = LicenseFileEncrypted
		h.transport.goOffline()
		h.clock.set(testNow.Add(day))
		manager := h.manager()

		h.expectNoError(manager.ImportLicense(h.t.Context(), ImportLicenseRequest{
			LicenseKey:  testLicenseKey,
			LicenseFile: testLicenseFile{algorithm: LicenseFileEncrypted, fingerprint: testDevice.Fingerprint}.build(),
		}))

		h.expectKind(manager, StateLicensed)
		seen := h.stored().LatestSeenAt
		h.expectTime(&seen, testNow.Add(day))
	})
}

func TestImportOfATrialFileIsATrial(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.transport.goOffline()
		manager := h.manager()

		h.expectNoError(manager.ImportLicense(h.t.Context(), ImportLicenseRequest{
			LicenseKey: testLicenseKey, LicenseFile: testLicenseFile{licenseExpiresAt: trialExpiresAtText, trial: true}.build(),
		}))

		h.expectTime(h.expectKind(manager, StateTrial).License.ExpiresAt, trialExpiresAt)
		if !h.stored().Trial {
			t.Error("The stored license is not a trial.")
		}
	})
}

func TestImportUnderAPolicyWithHeartbeatsNeedsAConfirmedLease(t *testing.T) {
	file := testLicenseFile{heartbeat: `{"required":true,"interval_seconds":3600,"grace_seconds":1800}`}.build()
	for name, answer := range map[string]string{"with a network": heartbeatBody, "without a network": ""} {
		t.Run(name, func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				h.transport.delays["validate"] = time.Second
				h.transport.set("heartbeat", answer)
				h.transport.set("validate", "")
				manager := h.manager()

				h.expectNoError(manager.ImportLicense(h.t.Context(), ImportLicenseRequest{LicenseKey: testLicenseKey, LicenseFile: file}))

				if answer == "" {
					h.expectUnverified(manager, ErrNetwork)
				} else {
					h.expectKind(manager, StateLicensed)
				}
				if paths := h.transport.sentPaths(); paths[0] != "heartbeat" || h.stored().HeartbeatSeconds != 3600 {
					t.Errorf("The requests are %v.", paths)
				}
			})
		})
	}
}

func TestImportUnderAPolicyWithProcessesNeedsAConfirmedLease(t *testing.T) {
	for name, answer := range map[string]string{"with a network": processSpawnedBody, "without a network": ""} {
		t.Run(name, func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				h.transport.goOffline()
				h.transport.set("processes/spawn", answer)
				manager := h.manager()

				h.expectNoError(manager.ImportLicense(h.t.Context(), ImportLicenseRequest{LicenseKey: testLicenseKey, LicenseFile: processesFile}))

				if answer == "" {
					h.expectUnverified(manager, ErrNetwork)
				} else {
					h.expectKind(manager, StateLicensed)
				}
				if paths := h.transport.sentPaths(); slices.Index(paths, "processes/spawn") != 0 || h.stored().ProcessHeartbeatSeconds != 300 {
					t.Errorf("The requests are %v.", paths)
				}
			})
		})
	}
}

func TestFailedImportKeepsTheStateAndStoresNoLicense(t *testing.T) {
	for name, test := range map[string]struct {
		change   func(h *managerTest)
		request  ImportLicenseRequest
		expected error
	}{
		"a file of another device":     {request: ImportLicenseRequest{LicenseFile: testLicenseFile{fingerprint: "other-device"}.build()}, expected: ErrInvalidLicenseFile},
		"another license key":          {request: ImportLicenseRequest{LicenseKey: "ATLAS-AAAAA-BBBBB-CCCCC-DDDDD"}, expected: ErrInvalidLicenseFile},
		"no algorithm":                 {change: func(h *managerTest) { h.algorithm = "" }, expected: ErrInvalidLicenseFile},
		"an expired file":              {change: func(h *managerTest) { h.clock.set(fileExpiresAt.Add(time.Second)) }, expected: ErrLicenseFileExpired},
		"a clock that moved back":      {request: ImportLicenseRequest{LatestSeenAt: testNow.Add(7 * day)}, expected: ErrClockMovedBack},
		"an expired license":           {request: ImportLicenseRequest{LicenseFile: testLicenseFile{licenseExpiresAt: "2027-01-01T00:00:00Z"}.build()}, expected: ErrLicenseRefused},
		"a store that cannot be saved": {change: func(h *managerTest) { h.store.saveErr = errStoreFails }, expected: ErrStorageUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				if test.change != nil {
					test.change(h)
				}
				if test.request.LicenseKey == "" {
					test.request.LicenseKey = testLicenseKey
				}
				if test.request.LicenseFile == "" {
					test.request.LicenseFile = checkedOutFile
				}
				manager := h.manager()

				h.expectError(manager.ImportLicense(h.t.Context(), test.request), test.expected)

				h.expectKind(manager, StateLoading)
				h.expectNothingStored()
				h.expectPaths()
			})
		})
	}
}

func TestImportKeepsALaterLatestSeenTime(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.transport.goOffline()
		manager := h.manager()

		h.expectNoError(manager.ImportLicense(h.t.Context(), ImportLicenseRequest{
			LicenseKey: testLicenseKey, LicenseFile: checkedOutFile, LatestSeenAt: testNow.Add(200 * time.Second),
		}))

		seen := h.stored().LatestSeenAt
		h.expectTime(&seen, testNow.Add(200*time.Second))
	})
}

func TestImportWhenALicenseIsStoredFails(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{})
		manager := h.manager()

		err := manager.ImportLicense(h.t.Context(), ImportLicenseRequest{LicenseKey: testLicenseKey, LicenseFile: checkedOutFile})

		h.expectError(err, ErrLicenseAlreadyStored)
		h.expectKind(manager, StateLoading)
		if h.stored().LicenseFile != "" {
			t.Error("The stored license changed.")
		}
	})
}

func TestForgetRemovesTheLicenseWithoutARequest(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		manager := h.startedManager()
		synctest.Wait()

		h.expectNoError(manager.Forget(h.t.Context()))

		h.expectKind(manager, StateUnlicensed)
		h.expectPaths("validate", "check-out")
		h.expectNothingStored()
	})
}

func TestForgetRemovesAStoredLicenseThatCannotBeRead(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.store.value = []byte(`{"version":2,"license_key":"KEY"}`)
		manager := h.startedManager()
		h.expectError(h.expectKind(manager, StateStorageUnavailable).Err, ErrStorageUnavailable)

		h.expectNoError(manager.Forget(h.t.Context()))

		h.expectKind(manager, StateUnlicensed)
		h.expectNothingStored()
		h.expectNoError(manager.ImportLicense(h.t.Context(), ImportLicenseRequest{LicenseKey: testLicenseKey, LicenseFile: checkedOutFile}))
		h.expectKind(manager, StateLicensed)
	})
}

func TestForgetThatCannotDeleteIsStorageUnavailable(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{})
		h.store.deleteErr = errStoreFails
		manager := h.manager()

		h.expectError(manager.Forget(h.t.Context()), ErrStorageUnavailable)

		h.expectKind(manager, StateStorageUnavailable)
		if h.stored().LicenseKey != testLicenseKey {
			t.Error("The license is not stored.")
		}
	})
}

func TestStoredLicenseIsKnownAfterStartAndUntilForget(t *testing.T) {
	expect := func(h *managerTest, manager *LicenseManager, key string, user *LicenseUser) {
		h.t.Helper()
		if manager.StoredLicenseKey() != key || !reflect.DeepEqual(manager.StoredUser(), user) {
			h.t.Errorf("The stored license is %q with the user %v.", manager.StoredLicenseKey(), manager.StoredUser())
		}
	}
	for kind, change := range map[StateKind]func(h *managerTest){
		StateLicensed:   func(h *managerTest) {},
		StateUnverified: func(h *managerTest) { h.transport.goOffline() },
		StateTrialEnded: func(h *managerTest) { h.transport.set("validate", trialEndedBody) },
		StateRefused:    func(h *managerTest) { h.transport.set("validate", refusedBody(ReasonNotClaimed)) },
	} {
		t.Run(string(kind), func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				h.save(storedLicense{})
				change(h)
				manager := h.manager()
				expect(h, manager, "", nil)

				manager.Start(h.t.Context())
				h.expectKind(manager, kind)
				expect(h, manager, testLicenseKey, testUser)

				h.expectNoError(manager.Forget(h.t.Context()))
				expect(h, manager, "", nil)
			})
		})
	}
}

func TestReleasedDeviceIsActivatedAgainWithTheStoredLicense(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{})
		h.algorithm = ""
		h.transport.set("validate", refusedBody(ReasonNotClaimed))
		manager := h.startedManager()
		h.expectRefused(manager, ReasonNotClaimed)

		h.expectNoError(manager.Activate(h.t.Context(), ActivateRequest{LicenseKey: manager.StoredLicenseKey(), User: manager.StoredUser()}))

		h.expectKind(manager, StateLicensed)
		h.expectPaths("validate", "claim")
		if *h.stored().User != *testUser {
			t.Error("The user is not stored.")
		}
	})
}

func TestActivationOfAnotherKeyChangesTheStoredLicense(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{})
		h.algorithm = ""
		manager := h.startedManager()

		h.expectNoError(manager.Activate(h.t.Context(), ActivateRequest{LicenseKey: " other-key ", User: &LicenseUser{ExternalRef: "user-7"}}))

		if manager.StoredLicenseKey() != "OTHER-KEY" || manager.StoredUser().ExternalRef != "user-7" || h.stored().LicenseKey != "OTHER-KEY" {
			t.Errorf("The stored key is %q.", manager.StoredLicenseKey())
		}
	})
}

func TestLastErrorIsTheErrorOfTheLatestValidation(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		h.transport.goOffline()
		manager := h.startedManager()
		synctest.Wait()
		h.expectError(manager.LastError(), ErrNetwork)
		h.expectKind(manager, StateLicensed)

		h.transport.set("validate", untrackedValidBody)
		h.transport.set("check-out", checkOutBody(checkedOutFile))
		h.expectNoError(manager.Refresh(h.t.Context()))
		if manager.LastError() != nil {
			t.Errorf("The last error is %v.", manager.LastError())
		}
	})
}

func TestLastErrorIsTheErrorOfTheCheckOut(t *testing.T) {
	for name, test := range map[string]struct {
		body     string
		expected error
	}{
		"no network":            {expected: ErrNetwork},
		"a file of another key": {body: checkOutBody(testLicenseFile{licenseKey: "OTHER-KEY"}.build()), expected: ErrInvalidLicenseFile},
	} {
		t.Run(name, func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				h.save(storedLicense{})
				h.transport.set("check-out", test.body)
				manager := h.startedManager()

				h.expectKind(manager, StateLicensed)
				h.expectError(manager.LastError(), test.expected)
			})
		})
	}
}

func TestRefusalAndReleaseClearTheLastError(t *testing.T) {
	for name, call := range map[string]func(manager *LicenseManager, ctx context.Context) error{
		"refusal": (*LicenseManager).Refresh,
		"release": (*LicenseManager).Release,
	} {
		t.Run(name, func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				h.save(storedLicense{})
				h.transport.goOffline()
				manager := h.startedManager()
				h.expectError(manager.LastError(), ErrNetwork)

				h.transport.set("validate", suspendedBody)
				h.transport.set("release", releasedBody)
				h.expectNoError(call(manager, h.t.Context()))

				if manager.LastError() != nil {
					t.Errorf("The last error is %v.", manager.LastError())
				}
			})
		})
	}
}

func TestCallsRunOneAtATimeInTheirOrder(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{})
		h.algorithm = ""
		manager := h.startedManager()
		h.transport.delays["validate"] = time.Second

		results := make(chan error, 3)
		for _, call := range []func(context.Context) error{manager.Refresh, manager.Refresh, manager.Release} {
			go func() { results <- call(h.t.Context()) }()
			synctest.Wait()
		}
		for range 3 {
			h.expectNoError(<-results)
		}

		h.expectPaths("validate", "validate", "validate", "release")
		h.expectKind(manager, StateUnlicensed)
	})
}

func TestCallStopsWaitingForAnotherCallWhenItsContextEnds(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{})
		h.algorithm = ""
		manager := h.startedManager()
		h.transport.delays["validate"] = 10 * time.Second
		refreshed := make(chan error, 1)
		go func() { refreshed <- manager.Refresh(h.t.Context()) }()
		synctest.Wait()

		ctx, cancel := context.WithTimeout(h.t.Context(), time.Second)
		defer cancel()
		h.expectError(manager.Release(ctx), context.DeadlineExceeded)

		h.expectNoError(<-refreshed)
		h.expectNoError(manager.Release(h.t.Context()))
		h.expectPaths("validate", "validate", "release")
	})
}

func TestStopReleasesTheDeviceUnderAPolicyWithHeartbeats(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.algorithm = ""
		h.transport.set("claim", heartbeatBody)
		manager := h.manager()
		h.expectNoError(manager.Activate(h.t.Context(), ActivateRequest{LicenseKey: testLicenseKey}))

		manager.Stop(h.t.Context())

		h.expectPaths("claim", "release")
		h.expectKind(manager, StateLicensed)
		if h.stored().LicenseKey != testLicenseKey {
			t.Error("The key is not stored.")
		}

		h.transport.set("validate", strings.Replace(refusedBody(ReasonNotClaimed), heartbeatNotRequired, heartbeatRequired, 1))
		manager.Start(h.t.Context())
		h.expectKind(manager, StateLicensed)
		h.expectPaths("claim", "release", "validate", "claim")
	})
}

func TestStopReportsTheExitOfTheProcess(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.algorithm = ""
		h.transport.set("claim", processOnlyBody)
		h.transport.set("processes/spawn", processOnlyBody)
		h.transport.set("processes/exit", exitedBody)
		manager := h.manager()
		h.expectNoError(manager.Activate(h.t.Context(), ActivateRequest{LicenseKey: testLicenseKey}))
		h.expectKind(manager, StateLicensed)

		manager.Stop(h.t.Context())

		h.expectPaths("claim", "processes/spawn", "processes/exit")
	})
}

// A short run of a command-line tool must still see a revocation, so Stop waits for the validation.
func TestStopLetsTheValidationInTheBackgroundFinish(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		h.transport.set("validate", suspendedBody)
		h.transport.delays["validate"] = time.Second
		manager := h.startedManager()
		synctest.Wait()

		manager.Stop(h.t.Context())

		if stored := h.stored(); stored.LicenseFile != "" || stored.Refusal == nil {
			t.Errorf("The stored license is %+v.", stored)
		}
	})
}

func TestStopEndsAValidationThatTakesTooLong(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		h.transport.delays["validate"] = time.Minute
		manager := h.startedManager()
		synctest.Wait()
		h.clock.advance(time.Hour)

		start := time.Now()
		manager.Stop(h.t.Context())

		if waited := time.Since(start); waited != 2*time.Second {
			t.Errorf("The stop waited for %v.", waited)
		}
		h.expectKind(manager, StateLicensed)
		if manager.LastError() != nil {
			t.Errorf("The last error is %v.", manager.LastError())
		}
		seen := h.stored().LatestSeenAt
		h.expectTime(&seen, testNow.Add(time.Hour+2*time.Second))
	})
}

// The first answer corrects a clock that is behind. The lease must then still last for its interval.
func TestActivationWithAClockThatIsBehindHasARunningLease(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.algorithm = ""
		h.clock.set(testNow.Add(-3 * time.Hour))
		h.transport.set("claim", validBody)
		h.transport.set("processes/spawn", spawnedBody)
		manager := h.manager()

		h.expectNoError(manager.Activate(h.t.Context(), ActivateRequest{LicenseKey: testLicenseKey}))

		h.expectKind(manager, StateLicensed)
		h.expectTime(&manager.schedule.deviceEndsAt, testNow.Add(90*time.Minute))
	})
}

func TestStartWithoutANetworkUnderALeaseIsUnverifiedWithAValidFile(t *testing.T) {
	for name, license := range map[string]storedLicense{
		"heartbeats": {HeartbeatSeconds: 3600},
		"processes":  {ProcessHeartbeatSeconds: 300},
		"both":       {HeartbeatSeconds: 3600, ProcessHeartbeatSeconds: 300},
	} {
		t.Run(name, func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				license.LicenseFile = checkedOutFile
				h.save(license)
				h.transport.goOffline()

				manager := h.startedManager()
				h.expectUnverified(manager, ErrNetwork)

				synctest.Wait()
				h.expectUnverified(manager, ErrNetwork)
				h.expectError(manager.Refresh(h.t.Context()), ErrNetwork)
				h.expectUnverified(manager, ErrNetwork)
			})
		})
	}
}

func TestLicenseFileWithHeartbeatsNeedsAConfirmedLease(t *testing.T) {
	file := testLicenseFile{heartbeat: `{"required":true,"interval_seconds":3600,"grace_seconds":1800}`}.build()
	for name, answer := range map[string]string{"with a network": heartbeatBody, "without a network": ""} {
		t.Run(name, func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				h.save(storedLicense{LicenseFile: file})
				h.transport.goOffline()
				h.transport.set("heartbeat", answer)

				manager := h.startedManager()
				synctest.Wait()

				if answer == "" {
					h.expectUnverified(manager, ErrNetwork)
				} else {
					h.expectKind(manager, StateLicensed)
				}
				if h.stored().HeartbeatSeconds != 3600 {
					t.Errorf("The stored license is %+v.", h.stored())
				}

				manager.Stop(h.t.Context())
				h.expectPaths("heartbeat", "validate", "release")
			})
		})
	}
}

func TestLicenseFileWithProcessesNeedsAConfirmedLease(t *testing.T) {
	for name, answer := range map[string]string{"with a network": processSpawnedBody, "without a network": ""} {
		t.Run(name, func(t *testing.T) {
			runManagerTest(t, func(h *managerTest) {
				h.save(storedLicense{LicenseFile: processesFile})
				h.transport.goOffline()
				h.transport.set("processes/spawn", answer)

				manager := h.startedManager()
				synctest.Wait()

				if answer == "" {
					h.expectUnverified(manager, ErrNetwork)
				} else {
					h.expectKind(manager, StateLicensed)
				}
				if h.stored().ProcessHeartbeatSeconds != 300 {
					t.Errorf("The stored license is %+v.", h.stored())
				}
				h.expectPaths("processes/spawn", "validate")
			})
		})
	}
}

func TestLicenseFileReplacesTheStoredProcessInterval(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: processesFile, ProcessHeartbeatSeconds: 86400})
		h.transport.goOffline()

		h.expectUnverified(h.startedManager(), ErrNetwork)
		if h.stored().ProcessHeartbeatSeconds != 300 {
			t.Errorf("The stored license is %+v.", h.stored())
		}
	})
}

// A license keeps its own process limit after its policy stops tracking processes. A spawn is then refused, so
// the limit must not make the manager wait for a lease.
func TestLicenseFileWithOnlyAProcessLimitGrantsAccessWithoutANetwork(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: noProcessesFile})
		h.transport.goOffline()

		manager := h.startedManager()
		synctest.Wait()

		state := h.expectKind(manager, StateLicensed)
		if limit := state.License.Limits.MaxProcesses; limit == nil || *limit != 1 {
			t.Errorf("The limits are %+v.", state.License.Limits)
		}
		h.expectPaths("validate")
	})
}

func TestCopyDoesNotWriteBackALicenseThatAnotherCopyRemoved(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		running := h.startedManager()
		other := h.startedManager()
		synctest.Wait()

		h.expectNoError(other.Release(h.t.Context()))
		h.clock.advance(time.Hour)
		h.expectNoError(running.Refresh(h.t.Context()))
		running.Stop(h.t.Context())

		h.expectNothingStored()
	})
}

func TestCopyDoesNotReplaceALicenseThatAnotherCopyActivated(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{})
		h.algorithm = ""
		running := h.startedManager()
		other := h.startedManager()

		h.expectNoError(other.Activate(h.t.Context(), ActivateRequest{LicenseKey: "OTHER-KEY"}))
		h.clock.advance(time.Hour)
		h.expectNoError(running.Refresh(h.t.Context()))
		running.Stop(h.t.Context())

		if stored := h.stored(); stored.LicenseKey != "OTHER-KEY" {
			t.Errorf("The stored key is %s.", stored.LicenseKey)
		}
	})
}

func TestCopyWithoutANetworkKeepsARefusalThatAnotherCopyStored(t *testing.T) {
	runManagerTest(t, func(h *managerTest) {
		h.save(storedLicense{LicenseFile: checkedOutFile})
		running := h.startedManager()
		other := h.startedManager()
		synctest.Wait()
		h.transport.set("validate", suspendedBody)
		h.expectNoError(other.Refresh(h.t.Context()))

		h.transport.goOffline()
		h.clock.advance(time.Hour)
		h.expectError(running.Refresh(h.t.Context()), ErrNetwork)
		running.Stop(h.t.Context())

		if stored := h.stored(); stored.Refusal == nil || stored.LicenseFile != "" {
			t.Errorf("The stored license is %+v.", stored)
		}
	})
}

func TestManagerStoresTheLicenseInTheFolderOfTheConfig(t *testing.T) {
	config := newTestManagerConfig()
	config.StoreDir = filepath.Join(t.TempDir(), "service")
	server := newTestServer(untrackedValidBody)
	config.HTTPClient = &http.Client{Transport: roundTripFunc(server.answer)}
	config.DeviceIdentity = testDevice
	manager, err := NewLicenseManager(config)
	if err != nil {
		t.Fatal(err)
	}

	if err := manager.Activate(t.Context(), ActivateRequest{LicenseKey: testLicenseKey}); err != nil {
		t.Fatal(err)
	}

	files, err := filepath.Glob(filepath.Join(config.StoreDir, "*"))
	if err != nil || len(files) != 1 || filepath.Base(files[0]) != "license.prod000000000001.json" {
		t.Errorf("The files are %v.", files)
	}
}
