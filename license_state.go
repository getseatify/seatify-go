package seatify

import (
	"context"
	"time"
)

// State is the state of the stored license of a [LicenseManager].
//
// Decide on GrantsAccess. Use Kind to choose the window or the message for the user. A later version of
// the SDK can add a kind, so handle a kind that you do not know like [StateUnlicensed].
type State struct {
	Kind StateKind

	// License is the license when it is known. It is never nil when GrantsAccess is true. It is nil in
	// [StateLoading], [StateUnlicensed], [StateUnverified] and [StateStorageUnavailable], and after a
	// refusal without a license, such as [ReasonLicenseNotFound]. Do not change its values.
	License *ManagedLicense

	// Reason is the cause of [StateRefused]. It is empty in every other state.
	Reason LicenseReason

	// Err is the cause of [StateUnverified] and [StateStorageUnavailable]. It is nil in every other
	// state.
	Err error
}

// GrantsAccess returns true for [StateLicensed] and [StateTrial].
func (s State) GrantsAccess() bool {
	return s.Kind == StateLicensed || s.Kind == StateTrial
}

// StateKind is the kind of a [State].
type StateKind string

const (
	// StateLoading means that [LicenseManager.Start] has not finished yet.
	StateLoading StateKind = "loading"

	// StateUnlicensed means that no license is stored. Ask the user for a license key and call
	// [LicenseManager.Activate], or call [LicenseManager.StartTrial].
	StateUnlicensed StateKind = "unlicensed"

	// StateLicensed means that the License API or a valid license file confirmed the license.
	StateLicensed StateKind = "licensed"

	// StateTrial means that the License API or a valid license file confirmed a trial that still runs.
	// ExpiresAt of the license is the end of the trial.
	StateTrial StateKind = "trial"

	// StateTrialEnded means that the trial has ended. The license key stays stored. Ask the user to buy
	// a license, and call [LicenseManager.Activate] with the paid license key.
	StateTrialEnded StateKind = "trial_ended"

	// StateRefused means that the License API refused the stored license, or that the stored license file
	// shows an expired license. The license key stays stored. The manager stores the refusal, so a later
	// start without a network shows the same state.
	//
	// [ReasonProcessLimitReached] means that the device already runs as many copies of the application as
	// the policy allows. Ask the user to close another copy. The manager tries again after
	// RetryInterval, and [LicenseManager.Refresh] tries again immediately.
	StateRefused StateKind = "refused"

	// StateUnverified means that a license is stored, but that neither the License API nor a license file
	// confirmed it. Err has the cause, such as [ErrNetwork] or [ErrLicenseFileExpired]. Ask the user to
	// connect to the internet. The manager tries again by itself, and [LicenseManager.Refresh] tries
	// again immediately.
	//
	// Under a policy that requires heartbeats or counts concurrent runs, the state is also unverified
	// when the License API has not confirmed this run, even with a valid license file.
	StateUnverified StateKind = "unverified"

	// StateStorageUnavailable means that the stored license cannot be read or written. Err has the cause.
	// Call [LicenseManager.Start] again when the cause is gone. When the stored license is damaged,
	// [LicenseManager.Activate] replaces it and [LicenseManager.Forget] removes it.
	StateStorageUnavailable StateKind = "storage_unavailable"
)

// ManagedLicense is the license of a [LicenseManager].
type ManagedLicense struct {
	// LicenseKey is the license key, without spaces around it and in upper case.
	LicenseKey string

	// User is the user of the activation. It is nil when the activation had no user.
	User *LicenseUser

	ID string

	// Name is empty when the license has no name.
	Name string

	Status LicenseStatus

	// Expired is true when the expiry date and the grace period have passed. An expired license still
	// grants access when the policy uses Keep access or Perpetual fallback.
	Expired bool

	// ExpiresAt is nil when the license has no expiry date.
	ExpiresAt *time.Time

	Entitlements []Entitlement

	Limits Limits

	// VerifiedAt is the time when Seatify last confirmed the license. This is the signed date of the
	// last answer, or the issue time of the license file when the License API could not be reached.
	VerifiedAt time.Time

	// LicenseFileExpiresAt is the time until which the license works without the License API. It is nil
	// when no license file is stored.
	LicenseFileExpiresAt *time.Time
}

type stateListener struct {
	pending []State
	wake    chan struct{}
}

// Updates returns a channel that starts with the current state and then gives each new state. The
// channel is closed when ctx ends. A slow reader does not stop the manager.
//
//	for state := range manager.Updates(ctx) {
//		showState(state)
//	}
func (m *LicenseManager) Updates(ctx context.Context) <-chan State {
	updates := make(chan State)
	listener := &stateListener{wake: make(chan struct{}, 1)}

	m.mu.Lock()
	listener.pending = []State{m.state}
	m.listeners[listener] = struct{}{}
	m.mu.Unlock()

	go func() {
		defer close(updates)
		defer func() {
			m.mu.Lock()
			delete(m.listeners, listener)
			m.mu.Unlock()
		}()

		for {
			m.mu.Lock()
			states := listener.pending
			listener.pending = nil
			m.mu.Unlock()

			for _, state := range states {
				select {
				case updates <- state:
				case <-ctx.Done():
					return
				}
			}

			select {
			case <-listener.wake:
			case <-ctx.Done():
				return
			}
		}
	}()

	return updates
}
