package seatify

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"
)

const (
	defaultRefreshInterval = 7 * 24 * time.Hour
	defaultRetryInterval   = time.Hour

	// The clock of the device can change while the schedule sleeps, so the schedule reads the clock again
	// at least once an hour.
	longestSleep = time.Hour

	// The timers of Go can stop while the device sleeps, and Go gives no notice when the device wakes. A short
	// timer finds the work that became due in that time.
	wakeCheckInterval = time.Minute

	// The status 429 has no signature. A wrong Retry-After must not stop the validations for good.
	maxRetryAfter = 24 * time.Hour
)

// A time that is zero is due, except refreshAt. Without a refreshAt, no validation is planned.
type schedule struct {
	refreshAt          time.Time
	heartbeatAt        time.Time
	deviceEndsAt       time.Time
	spawned            bool
	spawnAt            time.Time
	processHeartbeatAt time.Time
	processEndsAt      time.Time
	waitsForLease      bool
}

type pendingTrialStart struct {
	user    *LicenseUser
	retryAt time.Time
}

func (m *LicenseManager) enter(ctx context.Context) (leave func(), err error) {
	t, err := m.calls.enter(ctx)
	if err != nil {
		return nil, err
	}

	return func() {
		m.plan(0)
		t.leave()
	}, nil
}

func (m *LicenseManager) beginSchedule() {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.run == nil || m.run.Err() != nil {
		m.run, m.endRun = context.WithCancelCause(context.Background())
	}
}

func (m *LicenseManager) endSchedule() {
	m.cancelScheduledWork()

	m.mu.Lock()
	defer m.mu.Unlock()
	m.run, m.endRun = nil, nil
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
}

func (m *LicenseManager) cancelScheduledWork() {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.endRun != nil {
		m.endRun(errStopped)
	}
}

// Only the call that runs in the queue plans the next work, because each call can change the times.
func (m *LicenseManager) plan(shortestSleep time.Duration) {
	delay := max(m.timeUntilWork(), shortestSleep)

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	if m.run == nil || m.run.Err() != nil || m.stored == nil && m.pendingTrial == nil {
		return
	}

	run := m.run
	if delay == 0 {
		// The work gets its turn now, so a stop right after a start waits for the validation.
		t := m.calls.reserve()
		go m.work(run, t)

		return
	}
	m.workAt = m.clock.uptime() + delay
	m.timer = time.AfterFunc(min(delay, wakeCheckInterval), func() { m.wake(run) })
}

func (m *LicenseManager) wake(run context.Context) {
	m.mu.Lock()
	if run.Err() != nil || m.timer == nil {
		m.mu.Unlock()
		return
	}
	if remaining := m.workAt - m.clock.uptime(); remaining > 0 {
		m.timer.Reset(min(remaining, wakeCheckInterval))
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()

	m.work(run, m.calls.reserve())
}

func (m *LicenseManager) work(run context.Context, t turn) {
	if err := t.wait(run); err != nil {
		t.giveUp()
		return
	}
	defer t.leave()
	if run.Err() != nil {
		return
	}

	m.runScheduledWork(run)
	m.plan(dueTolerance)
}

// The state has the result of the work, so its errors are not returned.
func (m *LicenseManager) runScheduledWork(ctx context.Context) {
	if pending := m.pendingTrial; pending != nil && m.isDue(pending.retryAt) {
		m.finishTrialStart(ctx, pending.user, m.beginTrial(ctx, pending.user))

		return
	}
	if m.stored == nil {
		return
	}
	defer func() { _ = m.storeTime() }()

	now := m.now()
	state := m.State()
	switch {
	case state.Kind == StateTrial && isReached(state.License.ExpiresAt, now):
		m.endTrial(*state.License)
	case state.Kind == StateLicensed && isReached(m.expiryCheckTime(*state.License), now) && !errors.Is(m.LastError(), ErrRateLimited):
		m.schedule.refreshAt = now
	}

	switch {
	case isReached(&m.schedule.refreshAt, now):
		_ = m.confirm(ctx, m.checkStoredFile())
	case m.isActive() && m.confirmed != nil:
		_ = m.grant(ctx, *m.confirmed)
	}
}

func (m *LicenseManager) timeUntilWork() time.Duration {
	now := m.now()
	times := []time.Time{now.Add(longestSleep)}
	if m.pendingTrial != nil {
		times = append(times, m.pendingTrial.retryAt)
	}

	if m.stored != nil {
		if !m.schedule.refreshAt.IsZero() {
			times = append(times, m.schedule.refreshAt)
		}
		if m.isActive() {
			if m.stored.HeartbeatSeconds > 0 {
				times = append(times, m.schedule.heartbeatAt)
			}
			if m.stored.ProcessHeartbeatSeconds > 0 {
				if m.schedule.spawned {
					times = append(times, m.schedule.processHeartbeatAt)
				} else {
					times = append(times, m.schedule.spawnAt)
				}
			}
		}

		if state := m.State(); state.GrantsAccess() {
			ends := []time.Time{m.schedule.deviceEndsAt, m.schedule.processEndsAt}
			if end := m.expiryCheckTime(*state.License); end != nil {
				ends = append(ends, *end)
			}
			for _, end := range ends {
				if end.After(now) {
					times = append(times, end)
				}
			}
		}
	}

	return max(slices.MinFunc(times, time.Time.Compare).Sub(now), 0)
}

// The heartbeats and the spawn run only in these states. In every other state, only a validation can
// give the access back.
func (m *LicenseManager) isActive() bool {
	state := m.State()

	return state.GrantsAccess() || m.isOverProcessLimit() || state.Kind == StateUnverified && m.schedule.waitsForLease
}

func (m *LicenseManager) isOverProcessLimit() bool {
	return m.State().Reason == ReasonProcessLimitReached
}

// A trial policy has no grace period and always expires, so the trial ends at the expiry date of the
// license without a request.
func (m *LicenseManager) endTrial(license ManagedLicense) {
	m.schedule.waitsForLease = false
	m.setState(State{Kind: StateTrialEnded, License: endedTrial(license)})
}

func endedTrial(license ManagedLicense) *ManagedLicense {
	license.Status = StatusExpired
	license.Expired = true

	return &license
}

// A trial start at the first launch often runs before the network is ready. Only a failure that a later
// try can fix keeps the start pending. An application that cancels its call does not want the trial.
func (m *LicenseManager) finishTrialStart(ctx context.Context, user *LicenseUser, err error) {
	canRetry := errors.Is(err, ErrNetwork) || errors.Is(err, ErrInvalidSignature) || errors.Is(err, ErrRateLimited)
	if !canRetry || errors.Is(ctx.Err(), context.Canceled) {
		m.setPendingTrial(nil)
		return
	}

	m.setPendingTrial(&pendingTrialStart{user: user, retryAt: m.retryTime(ctx, err, m.retryInterval)})
	m.beginSchedule()
}

func (m *LicenseManager) setPendingTrial(pending *pendingTrialStart) {
	m.pendingTrial = pending

	m.mu.Lock()
	defer m.mu.Unlock()
	m.trialStartPending = pending != nil
}

// After the status 429, Seatify refuses each request until Retry-After has passed. When only the context
// of the call has ended, the network can still work, so the schedule sends the request immediately.
func (m *LicenseManager) retryTime(ctx context.Context, err error, wait time.Duration) time.Time {
	var limited *RateLimitedError
	if errors.As(err, &limited) {
		wait = max(wait, min(limited.RetryAfter, maxRetryAfter))
	} else if ctx.Err() != nil {
		wait = 0
	}

	return m.now().Add(wait)
}

// A lease lasts for the interval and the grace. A request that failed is sent again after a quarter of the
// interval, so a short outage does not end the lease.
func (m *LicenseManager) leaseRetryTime(ctx context.Context, err error, intervalSeconds int64) time.Time {
	return m.retryTime(ctx, err, min(time.Duration(intervalSeconds)*time.Second/4, m.retryInterval))
}

// The stored file grants access until its expiry. The next try after a failed validation runs right after
// that second, so the state does not grant access for longer.
func (m *LicenseManager) scheduleValidationRetry(ctx context.Context, err error, file fileOutcome) {
	m.schedule.refreshAt = m.retryTime(ctx, err, m.retryInterval)
	if errors.Is(err, ErrRateLimited) || !file.grantsAccess() {
		return
	}
	if end := file.license.LicenseFileExpiresAt.Add(dueTolerance); end.After(m.now()) {
		m.schedule.refreshAt = earliest(m.schedule.refreshAt, end)
	}
}

func (m *LicenseManager) scheduleRefresh(ctx context.Context, checkOutErr error) {
	now := m.now()
	file, hasFile := m.storedFileContents()
	refreshAt := now.Add(m.refreshInterval)

	switch {
	case hasFile && now.Before(renewalTime(file.Meta)):
		refreshAt = earliest(refreshAt, renewalTime(file.Meta))
	case checkOutErr != nil:
		// Without a license file, a start without a network is unverified. A file that is due for renewal
		// expires soon.
		refreshAt = m.retryTime(ctx, checkOutErr, m.retryInterval)
	case hasFile:
		// The new file failed a check, and another check-out gives the same file.
		refreshAt = earliest(refreshAt, latest(file.Meta.ExpiresAt, now.Add(m.retryInterval)))
	}
	m.schedule.refreshAt = refreshAt
}

// A license file is renewed when a quarter of its lifetime is left, so a short outage before its expiry
// does not end the access.
func renewalTime(file LicenseFileMeta) time.Time {
	return file.ExpiresAt.Add(-file.ExpiresAt.Sub(file.IssuedAt) / 4)
}

// The status of a license changes at its expiry date and again at the end of its grace period, so the
// license is checked again at each of these times. A check after a time moves VerifiedAt past it or
// changes the status, so the same time is not due twice.
func (m *LicenseManager) expiryCheckTime(license ManagedLicense) *time.Time {
	if license.ExpiresAt == nil {
		return nil
	}

	switch license.Status {
	case StatusActive:
		if license.ExpiresAt.After(license.VerifiedAt) {
			return license.ExpiresAt
		}
	case StatusGrace:
		if file, ok := m.storedFileContents(); ok && file.Expiration.GracePeriod > 0 {
			if end := license.ExpiresAt.Add(file.Expiration.GracePeriod); end.After(license.VerifiedAt) {
				return &end
			}
		}
		// Only a license file has the length of the grace period.
		retryAt := license.VerifiedAt.Add(m.retryInterval)

		return &retryAt
	}

	return nil
}

// A stored file that still shows the license as the validation shows it is kept, so most starts send no
// check-out and write no new file.
func (m *LicenseManager) needsNewLicenseFile(check LicenseCheck) bool {
	file, ok := m.storedFileContents()
	if !ok || check.License == nil {
		return true
	}
	now := m.now()
	if !now.Before(file.Meta.IssuedAt.Add(m.refreshInterval)) || !now.Before(renewalTime(file.Meta)) {
		return true
	}

	return check.License.ID != file.License.ID ||
		check.License.Name != file.License.Name ||
		check.License.Trial != file.License.Trial ||
		!isSameTime(check.License.ExpiresAt, file.License.ExpiresAt) ||
		!isSameLimit(check.Limits.MaxDevices, file.Limits.MaxDevices) ||
		!isSameLimit(check.Limits.MaxSeats, file.Limits.MaxSeats) ||
		!isSameLimit(check.Limits.MaxProcesses, file.Limits.MaxProcesses) ||
		check.Heartbeat != file.Heartbeat ||
		!isSameProcessHeartbeat(check.ProcessHeartbeat, file.ProcessHeartbeat) ||
		!slices.Equal(sortedEntitlements(check.Entitlements), sortedEntitlements(file.Entitlements))
}

func (m *LicenseManager) storedFileContents() (LicenseFileContents, bool) {
	if m.algorithm == "" || m.stored.LicenseFile == "" {
		return LicenseFileContents{}, false
	}
	contents, err := m.open(*m.stored)

	return contents, err == nil
}

func sortedEntitlements(entitlements []Entitlement) []Entitlement {
	return slices.SortedFunc(slices.Values(entitlements), func(a, b Entitlement) int { return cmp.Compare(a.Code, b.Code) })
}

func isSameTime(a, b *time.Time) bool {
	return a == b || a != nil && b != nil && a.Equal(*b)
}

func isSameLimit(a, b *int) bool {
	return a == b || a != nil && b != nil && *a == *b
}

// An older License API writes no process settings into the file. A new file can have them only when the policy
// tracks processes, so a file without them is otherwise kept.
func isSameProcessHeartbeat(check ProcessHeartbeatSettings, file *ProcessHeartbeatSettings) bool {
	if file == nil {
		return !check.Tracked
	}

	return check == *file
}

func isReached(date *time.Time, now time.Time) bool {
	return date != nil && !date.IsZero() && !now.Before(*date)
}

func earliest(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}

	return a
}

func latest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}

	return a
}
