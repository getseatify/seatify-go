package seatify

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"
)

const (
	// A start without a valid license file waits for the License API. A network that does not answer
	// must not keep the state at loading for the 60 seconds of a client.
	managerHTTPTimeout = 15 * time.Second

	// A program that ends must not wait long for its last requests. A command-line tool often runs for
	// less time than one request. Without this wait, the tool would never see a revocation or get a new
	// license file.
	stopTimeout = 2 * time.Second

	// Work that is due within this time runs together with the work that is due now.
	dueTolerance = time.Second
)

var errStopped = errors.New("seatify: the license manager was stopped")

// LicenseManagerConfig configures a [LicenseManager]. ProductID, PublishableKey, SigningKeyID and
// SigningKeys are required.
type LicenseManagerConfig struct {
	// ProductID is the ID of the product. The manager stores the license of each product in its own
	// file.
	ProductID string

	// PublishableKey is the publishable key of the product.
	PublishableKey string

	// SigningKeyID is the ID of the embedded key that Seatify signs the answers and the license files
	// with. Use the ID of the newest key in SigningKeys.
	SigningKeyID string

	// SigningKeys are the embedded public keys. Each key ID maps to an Ed25519 public key in Base64.
	// Keep an old key in the map after a rotation.
	SigningKeys map[string]string

	// LicenseFileAlgorithm is the algorithm of the license files of the policy. Leave it empty when the
	// policy does not allow offline validation. The manager then checks out no license file.
	LicenseFileAlgorithm LicenseFileAlgorithm

	// StoreDir is the folder of the stored license. Set it for a program without a user, such as a
	// system service. The default is the folder "seatify" in ~/Library/Application Support on macOS, in
	// %LocalAppData% on Windows, and in $XDG_CONFIG_HOME or ~/.config on Linux.
	StoreDir string

	// Store keeps the license in another place than a file. The manager ignores StoreDir when Store is
	// set.
	Store Store

	// BaseURL is the address of the License API. The default is https://license.seatify.dev.
	BaseURL string

	// HTTPClient sends the requests. The default client stops waiting after 15 seconds.
	HTTPClient *http.Client

	// DeviceIdentity is the source of the device that the manager sends. The default is
	// [SystemDeviceIdentity]. Set a [Device] to use your own fingerprint.
	DeviceIdentity DeviceIdentity

	// AppVersion is the version of the application, such as "2.4.1". The dashboard counts the devices
	// for each version.
	AppVersion string

	// AppBuild is the build of the application, such as "812".
	AppBuild string

	// OmitPlatform stops the manager from sending the platform, the version of the operating system and
	// the architecture of the processor.
	OmitPlatform bool

	// IncludeModel sends the model of the device, such as "Mac15,3" or "XPS 15 9530".
	IncludeModel bool

	// IncludeLocale sends the preferred language of the user as a language tag, such as "de-DE".
	IncludeLocale bool

	// RefreshInterval is the time after which the manager validates the license again. The default is
	// seven days. The manager also validates the license at its expiry date, at the end of its grace
	// period, and when a quarter of the lifetime of the license file is left.
	RefreshInterval time.Duration

	// RetryInterval is the time that the manager waits after a validation that failed, and after
	// [ReasonProcessLimitReached]. The default is one hour. After [ErrRateLimited], Seatify can
	// ask for a longer wait of up to one day.
	RetryInterval time.Duration
}

// LicenseManager keeps the license of the application on this device.
//
// The manager stores the license key, the user and the license file. It confirms the license with the
// License API. When the License API cannot be reached, it checks the stored license file instead.
//
// Call [LicenseManager.Start] when the application starts and [LicenseManager.Stop] when it ends. Read
// the result with [LicenseManager.State]. Between the two calls, the manager validates the license again,
// sends the heartbeats and renews the license file in the background.
//
// The manager is safe to use from several goroutines. Its calls run one at a time, in the order in
// which they arrive. A method that has a context stops waiting when the context ends.
//
// Several copies of the application can share one stored license. A copy never writes a license back that
// another copy released or replaced.
type LicenseManager struct {
	client          *LicenseClient
	signingKeys     map[string]string
	algorithm       LicenseFileAlgorithm
	refreshInterval time.Duration
	retryInterval   time.Duration
	store           licenseStore
	clock           managerClock
	calls           callQueue

	// Only the call that runs in the queue uses these fields.
	anchor       timeAnchor
	stored       *storedLicense
	confirmed    *ManagedLicense
	schedule     schedule
	pendingTrial *pendingTrialStart
	lastFailure  error

	mu                sync.Mutex
	state             State
	lastError         error
	shownKey          string
	shownUser         *LicenseUser
	trialStartPending bool
	listeners         map[*stateListener]struct{}

	// The run is nil while the schedule does not run. The mutex guards these fields too.
	run    context.Context
	endRun context.CancelCauseFunc
	timer  *time.Timer
	workAt time.Duration
}

type timeAnchor struct {
	date   time.Time
	uptime time.Duration
}

// The license is nil when no license file is stored, or when the file cannot be used. Err has the cause
// of a file that cannot be used.
type fileOutcome struct {
	license *ManagedLicense
	check   LicenseFileCheck
	err     error
}

func (o fileOutcome) grantsAccess() bool {
	return o.license != nil && o.check.Valid
}

// NewLicenseManager creates a manager. Call [LicenseManager.Start] next. The function returns
// [ErrInvalidSigningKey] when an embedded key is not a Base64 Ed25519 public key, or when SigningKeys
// has no key with the ID SigningKeyID.
func NewLicenseManager(config LicenseManagerConfig) (*LicenseManager, error) {
	if config.ProductID == "" {
		return nil, errors.New("seatify: the product ID is missing")
	}
	switch config.LicenseFileAlgorithm {
	case "", LicenseFileEncrypted, LicenseFilePlain:
	default:
		return nil, fmt.Errorf("seatify: the license file algorithm %q is not valid", config.LicenseFileAlgorithm)
	}

	if config.RefreshInterval < 0 || config.RetryInterval < 0 {
		return nil, errors.New("seatify: an interval of the license manager is negative")
	}
	if config.RefreshInterval == 0 {
		config.RefreshInterval = defaultRefreshInterval
	}
	if config.RetryInterval == 0 {
		config.RetryInterval = defaultRetryInterval
	}

	if config.HTTPClient == nil {
		config.HTTPClient = &http.Client{Timeout: managerHTTPTimeout}
	}
	if config.Store == nil {
		config.Store = fileStore{dir: config.StoreDir, productID: config.ProductID}
	}

	client, err := NewLicenseClient(LicenseClientConfig{
		PublishableKey: config.PublishableKey,
		SigningKeyID:   config.SigningKeyID,
		SigningKeys:    config.SigningKeys,
		BaseURL:        config.BaseURL,
		HTTPClient:     config.HTTPClient,
		DeviceIdentity: config.DeviceIdentity,
		AppVersion:     config.AppVersion,
		AppBuild:       config.AppBuild,
		OmitPlatform:   config.OmitPlatform,
		IncludeModel:   config.IncludeModel,
		IncludeLocale:  config.IncludeLocale,
	})
	if err != nil {
		return nil, err
	}

	return newLicenseManager(client, config, systemClock{}), nil
}

func newLicenseManager(client *LicenseClient, config LicenseManagerConfig, clock managerClock) *LicenseManager {
	return &LicenseManager{
		client:          client,
		signingKeys:     maps.Clone(config.SigningKeys),
		algorithm:       config.LicenseFileAlgorithm,
		refreshInterval: config.RefreshInterval,
		retryInterval:   config.RetryInterval,
		store:           licenseStore{values: config.Store},
		clock:           clock,
		anchor:          timeAnchor{date: clock.now(), uptime: clock.uptime()},
		state:           State{Kind: StateLoading},
		listeners:       map[*stateListener]struct{}{},
	}
}

// State returns the current state. The state is [StateLoading] until Start has finished.
func (m *LicenseManager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.state
}

// StoredLicenseKey returns the license key of the stored license. It is empty when no license is stored,
// before Start has loaded the license, and in [StateStorageUnavailable].
//
// Seatify has not necessarily confirmed the key. After [ReasonNotClaimed], this device was released, such
// as from the dashboard. Activate the stored license to claim it again:
//
//	manager.Activate(ctx, seatify.ActivateRequest{
//		LicenseKey: manager.StoredLicenseKey(),
//		User:       manager.StoredUser(),
//	})
func (m *LicenseManager) StoredLicenseKey() string {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.shownKey
}

// StoredUser returns the user of the stored license, or nil when the license has no user. The user is
// known in the same states as StoredLicenseKey.
func (m *LicenseManager) StoredUser() *LicenseUser {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.shownUser
}

// LastError returns the error of the latest validation or check-out that failed, or nil when the latest
// one succeeded.
//
// A validation that fails does not change the state while a valid license file is stored. Warn the user
// when the error is not nil and LicenseFileExpiresAt of the license is near.
//
// A refusal is an answer and clears the error. A heartbeat that fails does not set the error, because the
// state becomes [StateUnverified] when the lease ends. Activate, StartTrial and ImportLicense return their
// own errors and never set this one.
func (m *LicenseManager) LastError() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.lastError
}

// TrialStartPending returns true while the manager tries a failed [LicenseManager.StartTrial] again. Tell
// the user that the trial starts when the device is online.
//
// The result becomes false when the trial has started, and also when Seatify refused the trial. Call
// StartTrial again to get the error of a refusal.
func (m *LicenseManager) TrialStartPending() bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.trialStartPending
}

// Start loads the stored license and decides the state. The manager then keeps the license valid in the
// background until Stop.
//
// A valid license file grants access without waiting for the network. The manager then validates the
// license in the background, so a refusal can change the state after Start returns. Without a valid
// license file, Start waits for the validation.
//
// When the policy requires heartbeats or counts concurrent runs, Start also waits for these requests.
//
// Start does not fail, because the state has the result. The context limits only this call. When it ends
// before Seatify has answered, the manager validates the license in the background.
func (m *LicenseManager) Start(ctx context.Context) {
	leave, err := m.enter(ctx)
	if err != nil {
		return
	}
	defer leave()

	m.beginSchedule()
	m.resetRun()
	stored, err := m.store.load()
	m.setStored(stored)
	if err != nil {
		m.setState(State{Kind: StateStorageUnavailable, Err: err})
		return
	}
	if stored == nil {
		m.setState(State{Kind: StateUnlicensed})
		return
	}

	file := m.checkStoredFile()
	if !file.grantsAccess() {
		// The state has the result of the validation.
		_ = m.confirm(ctx, file)
		return
	}

	if err := m.persist(); err != nil {
		return
	}
	// A license file cannot show a suspension or a release. The validation right after the start lets a
	// revocation reach a device that has a network.
	m.schedule.refreshAt = m.now()
	_ = m.grant(ctx, *file.license)
}

// ActivateRequest is the request of [LicenseManager.Activate]. LicenseKey is required.
type ActivateRequest struct {
	// LicenseKey is the license key that the user entered. Spaces around the key and its case are
	// ignored.
	LicenseKey string

	// User is the person who uses the license. Set it when the policy binds users. The manager stores the
	// user and sends it again in a later claim.
	User *LicenseUser
}

// Activate claims the license for this device, checks out a license file and stores both.
//
// Activate returns [ErrLicenseRefused] when Seatify refuses the license, and [ErrInvalidLicenseFile] when
// LicenseFileAlgorithm is not the algorithm of the policy. After an error, the state and the stored
// license do not change. A check-out that fails on the network is not an error. The license is then
// stored without a file, and the manager tries the check-out again after RetryInterval.
//
// The activation replaces a stored license of another key without a release. Call Release first to free
// its device slot.
//
// A device that already runs too many copies of the application is not an error. The license is then
// stored, and the state is [StateRefused] with [ReasonProcessLimitReached].
func (m *LicenseManager) Activate(ctx context.Context, request ActivateRequest) error {
	leave, err := m.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()

	m.setPendingTrial(nil)
	license := storedLicense{LicenseKey: normalizedLicenseKey(request.LicenseKey), User: cloneUser(request.User)}

	sentAt := m.clock.uptime()
	check, err := m.client.Claim(ctx, ClaimRequest{LicenseKey: license.LicenseKey, User: license.User})
	if err != nil {
		return err
	}
	m.anchorTime(check.SignedAt)
	if !check.Valid {
		return refusalError(check.Reason)
	}

	return m.takeOver(ctx, license, check, sentAt)
}

// ManagedTrialRequest is the request of [LicenseManager.StartTrial]. Every field is optional.
type ManagedTrialRequest struct {
	// User is the person who uses the trial. Seatify stores the user when the trial is created.
	User *LicenseUser
}

// StartTrial starts the trial of the product on this device and stores the trial license.
//
// Each device gets one trial of the product. A device that starts the trial again gets the same trial
// with its original end, even after its stored license was deleted.
//
// A running trial gives [StateTrial]. An ended trial gives [StateTrialEnded], and a suspended trial gives
// [StateRefused]. These two cases are not errors, and the license key is stored.
//
// StartTrial returns [ErrLicenseRefused] when the device has no trial and Seatify refuses a new one. It
// returns [ErrLicenseAlreadyStored] when the stored license is not a trial. After an error, the state and
// the stored license do not change.
//
// When Seatify cannot be reached, StartTrial returns the error, and the manager sends the start again after
// RetryInterval until Seatify answers. [LicenseManager.TrialStartPending] is then true. Activate,
// ImportLicense, Release, Forget and Stop end the pending start, and so does the cancellation of ctx. The
// manager does not store a pending start, so call StartTrial again when the application starts the next
// time.
func (m *LicenseManager) StartTrial(ctx context.Context, request ManagedTrialRequest) error {
	leave, err := m.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()

	user := cloneUser(request.User)
	err = m.beginTrial(ctx, user)
	m.finishTrialStart(ctx, user, err)

	return err
}

func (m *LicenseManager) beginTrial(ctx context.Context, user *LicenseUser) error {
	// The application can start a trial before Start has loaded the stored license.
	current, err := m.store.load()
	if err != nil {
		return err
	}
	if current != nil && !current.Trial {
		return ErrLicenseAlreadyStored
	}

	sentAt := m.clock.uptime()
	start, err := m.client.StartTrial(ctx, StartTrialRequest{User: user})
	if err != nil {
		return err
	}
	m.anchorTime(start.Check.SignedAt)
	if start.LicenseKey == "" {
		return refusalError(start.Check.Reason)
	}

	license := storedLicense{LicenseKey: normalizedLicenseKey(start.LicenseKey), User: user, Trial: true}
	if license.User == nil && current != nil && current.LicenseKey == license.LicenseKey {
		license.User = current.User
	}
	if start.Check.Valid {
		return m.takeOver(ctx, license, start.Check, sentAt)
	}

	if start.Check.Reason == "" {
		return ErrUnreadableAnswer
	}
	license.LatestSeenAt = start.Check.SignedAt
	license.applySettings(start.Check)
	if err := m.store.save(license); err != nil {
		return err
	}
	m.resetRun()
	m.setStored(&license)
	m.setLastError(nil)
	m.schedule.refreshAt = m.now().Add(m.refreshInterval)
	m.beginSchedule()

	return m.refuse(start.Check.Reason, &start.Check)
}

// ImportLicenseRequest is the request of [LicenseManager.ImportLicense]. LicenseKey and LicenseFile are
// required.
type ImportLicenseRequest struct {
	LicenseKey string

	// User is the user of the earlier claim. Set it when the policy binds users.
	User *LicenseUser

	// LicenseFile is the license file that the application stored.
	LicenseFile string

	// LatestSeenAt is the latest time that the application has seen. Leave it zero when the application
	// has not stored one.
	LatestSeenAt time.Time
}

// ImportLicense takes over a license that this device has already claimed, such as a license that the
// application stored before it used the manager.
//
// The import needs a valid license file and no network. The manager validates the license in the
// background after the method returns. Use Activate for a new license.
//
// ImportLicense returns [ErrLicenseAlreadyStored] when the manager already stores a license. It returns
// the error of the license file when the file cannot be used, and [ErrLicenseRefused] when the file shows
// an expired license. After an error, the state and the stored license do not change.
func (m *LicenseManager) ImportLicense(ctx context.Context, request ImportLicenseRequest) error {
	leave, err := m.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()

	m.setPendingTrial(nil)
	// The application can call this method before Start has loaded the stored license.
	current, err := m.store.load()
	if err != nil {
		return err
	}
	if current != nil {
		return ErrLicenseAlreadyStored
	}
	if m.algorithm == "" {
		return ErrInvalidLicenseFile
	}

	license := storedLicense{
		LicenseKey:  normalizedLicenseKey(request.LicenseKey),
		User:        cloneUser(request.User),
		LicenseFile: request.LicenseFile,
	}
	contents, err := m.open(license)
	if err != nil {
		return err
	}
	check, err := contents.Check(LicenseFileCheckRequest{Now: m.now(), LatestSeenAt: request.LatestSeenAt})
	if err != nil {
		return err
	}
	if !check.Valid {
		return refusalError(check.Reason)
	}

	license.LatestSeenAt = check.LatestSeenAt
	license.Trial = contents.License.Trial
	if contents.Heartbeat.Required {
		license.HeartbeatSeconds = int64(contents.Heartbeat.Interval / time.Second)
	}
	if processes := contents.ProcessHeartbeat; processes != nil && processes.Tracked {
		license.ProcessHeartbeatSeconds = int64(processes.Interval / time.Second)
	}
	if err := m.store.save(license); err != nil {
		return err
	}
	m.resetRun()
	m.setStored(&license)
	m.setLastError(nil)
	m.schedule.refreshAt = m.now()
	m.beginSchedule()

	return m.grant(ctx, m.licenseFromFile(contents, check))
}

// Refresh validates the stored license with the License API. It checks out a new license file when the
// stored file is older than RefreshInterval, expires soon or no longer shows the license.
//
// The manager validates the license by itself. Call Refresh when the user asks for it, such as after the
// user closed another copy of the application.
//
// A refusal is not an error, because the state has the reason. Refresh returns an error when the License
// API cannot be reached. A valid license file then keeps the access. Refresh sends no request when no
// license is stored.
func (m *LicenseManager) Refresh(ctx context.Context) error {
	leave, err := m.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()

	if m.stored == nil {
		return nil
	}
	m.schedule.spawnAt = time.Time{}

	return m.confirm(ctx, m.checkStoredFile())
}

// Release frees the device slot and removes the stored license. Call it when the user moves the license
// to another device. The state becomes [StateUnlicensed].
//
// After an error, the stored license stays, so the user can release the device later. A trial stays on
// its device, so the manager removes a stored trial without a request. Release sends no request when no
// license is stored, or before Start has loaded the license.
func (m *LicenseManager) Release(ctx context.Context) error {
	leave, err := m.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()

	m.setPendingTrial(nil)
	if m.stored == nil {
		return nil
	}

	if !m.stored.Trial {
		release, err := m.client.Release(ctx, ReleaseRequest{LicenseKey: m.stored.LicenseKey})
		if err != nil {
			return err
		}
		if !release.Released {
			switch release.Reason {
			// The device holds no slot after these reasons. ReasonReleaseNotAllowed means that the license
			// is a trial license, although the stored license does not show it.
			case ReasonNotClaimed, ReasonLicenseNotFound, ReasonReleaseNotAllowed:
			default:
				m.trust(release.SignedAt)
				if err := m.persist(); err != nil {
					return err
				}

				return refusalError(release.Reason)
			}
		}
	}

	return m.removeStored()
}

// Forget removes the stored license without a request. The state becomes [StateUnlicensed]. The device
// keeps its device slot, and a later activation on this device uses the same slot.
//
// Forget also removes a stored license that cannot be read.
func (m *LicenseManager) Forget(ctx context.Context) error {
	leave, err := m.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()

	m.setPendingTrial(nil)

	return m.removeStored()
}

// Stop ends the work in the background and gives up the license on this device until the next Start. Call
// it before the program ends.
//
// Under a policy that requires heartbeats, the manager releases the device slot, and the next Start claims
// it again. Under a policy that counts concurrent runs, the manager reports the exit of this process. The
// license key stays stored, and the state does not change.
//
// Stop also gives the validation in the background time to finish. It waits for at most two seconds, or
// until ctx ends. Pass a context that has not ended, or the slot is taken until its lease ends.
func (m *LicenseManager) Stop(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, stopTimeout)
	defer cancel()

	t := m.calls.reserve()
	if err := t.wait(ctx); err != nil {
		m.cancelScheduledWork()

		// The canceled work ends quickly. The latest seen time can then still be stored.
		grace, cancelGrace := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancelGrace()
		if err := t.wait(grace); err != nil {
			// A call of the application still runs. It must not start the schedule again after this stop.
			go func() {
				<-t.previous
				m.setPendingTrial(nil)
				m.endSchedule()
				t.leave()
			}()

			return
		}
	}
	defer t.leave()

	m.setPendingTrial(nil)
	m.endSchedule()
	if m.stored == nil {
		return
	}
	_ = m.storeTime()

	// A request that fails is not sent again, because the slot is free when its lease ends.
	if m.stored.HeartbeatSeconds > 0 {
		_, _ = m.client.Release(ctx, ReleaseRequest{LicenseKey: m.stored.LicenseKey})
	} else if m.stored.ProcessHeartbeatSeconds > 0 && m.schedule.spawned {
		_, _ = m.client.ExitProcess(ctx, ProcessRequest{LicenseKey: m.stored.LicenseKey})
	}
	m.schedule = schedule{}
}

// The license passed its claim or its trial start.
func (m *LicenseManager) takeOver(ctx context.Context, license storedLicense, check LicenseCheck, sentAt time.Duration) error {
	license.LatestSeenAt = check.SignedAt
	license.applySettings(check)

	var checkOutErr error
	if m.algorithm != "" {
		// The license also works without a file, so an error of the check-out does not stop the activation.
		var checkOut LicenseCheckOut
		checkOut, checkOutErr = m.client.CheckOut(ctx, CheckOutRequest{LicenseKey: license.LicenseKey})
		if checkOutErr == nil {
			m.anchorTime(checkOut.SignedAt)
			license.LatestSeenAt = checkOut.SignedAt
			switch {
			case checkOut.Valid:
				license.LicenseFile = checkOut.LicenseFile
				if _, err := m.open(license); err != nil {
					return err
				}
			case checkOut.Reason != ReasonOfflineValidationNotEnabled:
				return refusalError(checkOut.Reason)
			}
		}
	}

	confirmed, err := m.licenseFromCheck(check, license)
	if err != nil {
		return err
	}
	if err := m.store.save(license); err != nil {
		return err
	}
	m.resetRun()
	m.setStored(&license)
	m.setLastError(nil)
	m.markClaimed(check, sentAt)
	m.scheduleRefresh(ctx, checkOutErr)
	m.beginSchedule()

	return m.grant(ctx, confirmed)
}

func (m *LicenseManager) removeStored() error {
	if err := m.store.delete(); err != nil {
		m.setState(State{Kind: StateStorageUnavailable, Err: err})
		return err
	}
	m.resetRun()
	m.setStored(nil)
	m.setLastError(nil)
	m.setState(State{Kind: StateUnlicensed})

	return nil
}

func (m *LicenseManager) resetRun() {
	m.schedule = schedule{}
	m.confirmed = nil
	m.lastFailure = nil
}

// Every failure except a storage failure falls back to the stored license file. An answer that fails its
// signature check, such as an answer from a captive portal, is handled like a network error.
func (m *LicenseManager) confirm(ctx context.Context, file fileOutcome) error {
	err := m.validate(ctx)
	if err == nil || errors.Is(err, ErrStorageUnavailable) {
		return err
	}
	// Stop ended the request, so the failure says nothing about the license or the network.
	if context.Cause(ctx) == errStopped {
		return err
	}

	m.setLastError(err)
	m.scheduleValidationRetry(ctx, err, file)
	if !file.grantsAccess() {
		m.schedule.waitsForLease = false
	}
	switch {
	case file.license != nil:
		if err := m.storeTime(); err != nil {
			m.setState(State{Kind: StateStorageUnavailable, Err: err})
			return err
		}
		if file.check.Valid {
			m.grantWithoutNetwork(ctx, *file.license, err)
			return err
		}
		m.setState(refusalState(file.check.Reason, file.license, m.stored.Trial))
	case m.stored.Refusal != nil:
		m.setState(m.storedRefusalState())
	case file.err != nil:
		m.setState(State{Kind: StateUnverified, Err: file.err})
	default:
		m.setState(State{Kind: StateUnverified, Err: err})
	}

	return err
}

func (m *LicenseManager) validate(ctx context.Context) error {
	licenseKey := m.stored.LicenseKey
	check, err := m.client.Validate(ctx, ValidateRequest{LicenseKey: licenseKey})
	if err != nil {
		return err
	}
	m.trust(check.SignedAt)

	// Under a policy with heartbeats, ReasonNotClaimed means that the lease ended while the application
	// did not run. Without heartbeats, it means that the device was released, and the device must not take
	// its slot again.
	if check.Reason == ReasonNotClaimed && check.Heartbeat.Required {
		sentAt := m.clock.uptime()
		check, err = m.client.Claim(ctx, ClaimRequest{LicenseKey: licenseKey, User: m.stored.User})
		if err != nil {
			return err
		}
		m.trust(check.SignedAt)
		if check.Valid {
			m.markClaimed(check, sentAt)
		}
	}

	m.stored.applySettings(check)
	m.schedule.refreshAt = m.now().Add(m.refreshInterval)
	if !check.Valid {
		m.setLastError(nil)
		return m.refuse(check.Reason, &check)
	}

	// The validation decides the state. A check-out that fails keeps the stored file until a later
	// check-out replaces it.
	var checkOutErr, fileErr error
	if m.algorithm != "" && m.needsNewLicenseFile(check) {
		var checkOut LicenseCheckOut
		checkOut, checkOutErr = m.client.CheckOut(ctx, CheckOutRequest{LicenseKey: licenseKey})
		if checkOutErr == nil {
			m.trust(checkOut.SignedAt)
			switch {
			case checkOut.Valid:
				renewed := *m.stored
				renewed.LicenseFile = checkOut.LicenseFile
				if _, fileErr = m.open(renewed); fileErr == nil {
					m.stored.LicenseFile = checkOut.LicenseFile
				}
			case checkOut.Reason == ReasonOfflineValidationNotEnabled:
				m.stored.LicenseFile = ""
			default:
				m.setLastError(nil)
				return m.refuse(checkOut.Reason, nil)
			}
		}
	}

	license, err := m.licenseFromCheck(check, *m.stored)
	if err != nil {
		return err
	}
	m.scheduleRefresh(ctx, checkOutErr)
	if err := m.persist(); err != nil {
		return err
	}
	m.setLastError(cmp.Or(checkOutErr, fileErr))

	return m.grant(ctx, license)
}

// Only a confirmed license reaches this method. The state becomes licensed only after the heartbeat and
// the spawn that are due, so a copy over the process limit is never licensed.
func (m *LicenseManager) grant(ctx context.Context, license ManagedLicense) error {
	m.confirmed = &license
	if m.stored.Refusal != nil {
		m.stored.Refusal = nil
		if err := m.persist(); err != nil {
			return err
		}
	}

	if granted, err := m.sendHeartbeatIfDue(ctx); err != nil || !granted {
		return err
	}
	if granted, err := m.keepProcessAlive(ctx); err != nil || !granted {
		return err
	}
	// Stop ended the requests, so their failure says nothing about the lease.
	if context.Cause(ctx) == errStopped {
		return nil
	}

	if m.leaseHasEnded() {
		if m.lastFailure == nil {
			m.lastFailure = &NetworkError{Err: errors.New("the lease of this run is not confirmed")}
		}
		m.waitForLease(m.lastFailure)

		return nil
	}
	m.schedule.waitsForLease = false
	m.setState(m.accessState(*m.confirmed))

	return nil
}

// The License API cannot be reached, so the heartbeat and the spawn wait for their next try. A start
// without a network then does not wait for more requests that fail.
func (m *LicenseManager) grantWithoutNetwork(ctx context.Context, license ManagedLicense, err error) {
	m.confirmed = &license
	if m.stored.HeartbeatSeconds > 0 && m.isDue(m.schedule.heartbeatAt) {
		m.schedule.heartbeatAt = m.leaseRetryTime(ctx, err, m.stored.HeartbeatSeconds)
	}
	if m.stored.ProcessHeartbeatSeconds > 0 && !m.schedule.spawned {
		if m.isOverProcessLimit() {
			return
		}
		if m.isDue(m.schedule.spawnAt) {
			m.schedule.spawnAt = m.leaseRetryTime(ctx, err, m.stored.ProcessHeartbeatSeconds)
		}
	}

	if m.leaseHasEnded() {
		m.waitForLease(err)
		return
	}
	m.schedule.waitsForLease = false
	m.setState(m.accessState(license))
}

func (m *LicenseManager) waitForLease(err error) {
	m.schedule.waitsForLease = true
	m.setState(State{Kind: StateUnverified, Err: err})
}

func (m *LicenseManager) accessState(license ManagedLicense) State {
	if m.stored.Trial {
		return State{Kind: StateTrial, License: &license}
	}

	return State{Kind: StateLicensed, License: &license}
}

// Under a policy with heartbeats or with processes, Seatify confirms each run through a lease. A license
// file cannot show that the lease still runs, so the file grants access only until the last confirmed
// lease ends. Otherwise a user who blocks the License API could run any number of copies, or a device
// whose slot was released.
func (m *LicenseManager) leaseHasEnded() bool {
	now := m.now()

	return m.stored.HeartbeatSeconds > 0 && !now.Before(m.schedule.deviceEndsAt) ||
		m.stored.ProcessHeartbeatSeconds > 0 && !now.Before(m.schedule.processEndsAt)
}

// The result is false when a refusal decided the state.
func (m *LicenseManager) sendHeartbeatIfDue(ctx context.Context) (bool, error) {
	if m.stored.HeartbeatSeconds == 0 || !m.isDue(m.schedule.heartbeatAt) {
		return true, nil
	}

	sentAt := m.clock.uptime()
	check, err := m.client.Heartbeat(ctx, HeartbeatRequest{LicenseKey: m.stored.LicenseKey})
	if err != nil {
		m.lastFailure = err
		m.schedule.heartbeatAt = m.leaseRetryTime(ctx, err, m.stored.HeartbeatSeconds)

		return true, nil
	}
	if err := m.recordAnswer(check); err != nil {
		return false, err
	}

	switch {
	case check.Valid:
		m.schedule.heartbeatAt = m.beatTime(check.Heartbeat.Interval)
		m.schedule.deviceEndsAt = m.leaseEnd(sentAt, check.Heartbeat.Interval, check.Heartbeat.Grace)

		return true, nil
	case check.Reason == ReasonNotClaimed && check.Heartbeat.Required:
		return m.claimAgain(ctx)
	case check.Reason == ReasonHeartbeatNotRequired:
		return true, nil
	default:
		return false, m.refuse(check.Reason, &check)
	}
}

// The result is false when a refusal decided the state.
func (m *LicenseManager) keepProcessAlive(ctx context.Context) (bool, error) {
	if m.stored.ProcessHeartbeatSeconds == 0 {
		return true, nil
	}
	if !m.schedule.spawned {
		if !m.isDue(m.schedule.spawnAt) {
			return !m.isOverProcessLimit(), nil
		}

		return m.spawn(ctx, false)
	}
	if !m.isDue(m.schedule.processHeartbeatAt) {
		return true, nil
	}

	sentAt := m.clock.uptime()
	check, err := m.client.ProcessHeartbeat(ctx, ProcessRequest{LicenseKey: m.stored.LicenseKey})
	if err != nil {
		m.lastFailure = err
		m.schedule.processHeartbeatAt = m.leaseRetryTime(ctx, err, m.stored.ProcessHeartbeatSeconds)

		return true, nil
	}
	if err := m.recordAnswer(check); err != nil {
		return false, err
	}

	switch {
	case check.Valid:
		m.markProcessAlive(check, sentAt)

		return true, nil
	case check.Reason == ReasonProcessNotSpawned:
		m.schedule.spawned = false

		return m.spawn(ctx, false)
	case check.Reason == ReasonNotClaimed && check.Heartbeat.Required:
		return m.claimAndSpawn(ctx)
	case check.Reason == ReasonProcessTrackingNotEnabled:
		m.schedule.spawned = false

		return true, nil
	default:
		return false, m.refuse(check.Reason, &check)
	}
}

// The result is false when a refusal decided the state.
func (m *LicenseManager) spawn(ctx context.Context, afterClaim bool) (bool, error) {
	sentAt := m.clock.uptime()
	check, err := m.client.SpawnProcess(ctx, ProcessRequest{LicenseKey: m.stored.LicenseKey})
	if err != nil {
		m.lastFailure = err
		m.schedule.spawnAt = m.leaseRetryTime(ctx, err, m.stored.ProcessHeartbeatSeconds)

		return true, nil
	}
	if err := m.recordAnswer(check); err != nil {
		return false, err
	}

	switch {
	case check.Valid:
		m.schedule.spawned = true
		m.schedule.spawnAt = time.Time{}
		m.markProcessAlive(check, sentAt)

		return true, nil
	case check.Reason == ReasonProcessLimitReached:
		m.schedule.spawnAt = m.now().Add(m.retryInterval)

		return false, m.refuse(check.Reason, nil)
	case check.Reason == ReasonNotClaimed && check.Heartbeat.Required && !afterClaim:
		return m.claimAndSpawn(ctx)
	case check.Reason == ReasonProcessTrackingNotEnabled:
		return true, nil
	default:
		return false, m.refuse(check.Reason, &check)
	}
}

// The result is false when a refusal decided the state.
func (m *LicenseManager) claimAndSpawn(ctx context.Context) (bool, error) {
	if claimed, err := m.claimAgain(ctx); err != nil || !claimed {
		return false, err
	}
	// Without a claim, the spawn would answer ReasonNotClaimed again, and that would look like a refusal.
	if m.lastFailure != nil {
		return true, nil
	}

	return m.spawn(ctx, true)
}

// The result is false when a refusal decided the state.
func (m *LicenseManager) claimAgain(ctx context.Context) (bool, error) {
	sentAt := m.clock.uptime()
	check, err := m.client.Claim(ctx, ClaimRequest{LicenseKey: m.stored.LicenseKey, User: m.stored.User})
	if err != nil {
		m.lastFailure = err
		m.schedule.heartbeatAt = m.leaseRetryTime(ctx, err, m.stored.HeartbeatSeconds)
		// The processes of the device ended with the old binding. A process request before the next claim
		// would only cause another claim.
		m.schedule.spawned = false
		m.schedule.spawnAt = m.schedule.heartbeatAt

		return true, nil
	}
	if err := m.recordAnswer(check); err != nil {
		return false, err
	}
	if !check.Valid {
		return false, m.refuse(check.Reason, &check)
	}

	m.markClaimed(check, sentAt)
	license, err := m.licenseFromCheck(check, *m.stored)
	if err != nil {
		return false, err
	}
	m.confirmed = &license

	return true, nil
}

// A claim starts the device lease. The processes of the device ended with the old binding.
func (m *LicenseManager) markClaimed(check LicenseCheck, sentAt time.Duration) {
	m.schedule = schedule{refreshAt: m.schedule.refreshAt, waitsForLease: m.schedule.waitsForLease}
	if check.Heartbeat.Required {
		m.schedule.heartbeatAt = m.beatTime(check.Heartbeat.Interval)
		m.schedule.deviceEndsAt = m.leaseEnd(sentAt, check.Heartbeat.Interval, check.Heartbeat.Grace)
	}
}

func (m *LicenseManager) markProcessAlive(check LicenseCheck, sentAt time.Duration) {
	m.schedule.processHeartbeatAt = m.beatTime(check.ProcessHeartbeat.Interval)
	m.schedule.processEndsAt = m.leaseEnd(sentAt, check.ProcessHeartbeat.Interval, check.ProcessHeartbeat.Grace)
}

// The lease starts when Seatify receives the request. The time of sending is earlier, so the lease of the
// manager never ends after the lease on the server. The uptime measures the time since the sending,
// because the answer can correct the time of the manager.
func (m *LicenseManager) leaseEnd(sentAt, interval, grace time.Duration) time.Time {
	return m.now().Add(sentAt - m.clock.uptime() + interval + grace)
}

// Without a grace period, a lease ends exactly one interval after the heartbeat. Each heartbeat is sent a
// tenth of the interval early, but at most one minute early, so it arrives in time.
func (m *LicenseManager) beatTime(interval time.Duration) time.Time {
	return m.now().Add(interval - min(interval/10, time.Minute))
}

func (m *LicenseManager) isDue(date time.Time) bool {
	return !m.now().Add(dueTolerance).Before(date)
}

// The clock of the device can be set back while the application runs. A clock that the user cannot set
// measures the time since the anchor, so the time of the manager does not move back with the clock of the
// device.
func (m *LicenseManager) now() time.Time {
	continued := m.anchor.date.Add(m.clock.uptime() - m.anchor.uptime)
	if now := m.clock.now(); now.After(continued) {
		return now
	}

	return continued
}

// The signed date of an answer is the real time. It can be earlier than the time of the manager when the
// clock of the device was set forward.
func (m *LicenseManager) anchorTime(signedAt time.Time) {
	m.anchor = timeAnchor{date: signedAt, uptime: m.clock.uptime()}
}

// The latest seen time also moves back to the signed date. A clock that was set far forward by mistake
// would otherwise leave a latest seen time in the future, and every later start without a network would
// refuse the license file.
func (m *LicenseManager) trust(signedAt time.Time) {
	m.anchorTime(signedAt)
	m.stored.LatestSeenAt = signedAt
}

func (m *LicenseManager) recordAnswer(check LicenseCheck) error {
	m.trust(check.SignedAt)
	m.lastFailure = nil
	if !m.stored.applySettings(check) {
		return nil
	}
	// The stored license file still has the old settings. A validation replaces the file.
	m.schedule.refreshAt = m.now()

	return m.persist()
}

// Each run moves the latest seen time forward by its length. A clock that is set to the same date before
// each start then cannot keep a license file valid. Only the time is written, because another copy of the
// application can have stored a newer license file or a refusal since the last save.
func (m *LicenseManager) storeTime() error {
	now := m.now()
	if now.After(m.stored.LatestSeenAt) {
		m.stored.LatestSeenAt = now
	}

	current, err := m.store.load()
	if err != nil {
		return err
	}
	if current == nil || current.LicenseKey != m.stored.LicenseKey || !m.stored.LatestSeenAt.After(current.LatestSeenAt) {
		return nil
	}
	current.LatestSeenAt = m.stored.LatestSeenAt

	return m.store.save(*current)
}

// Another copy of the application can release or replace the license while this copy runs. A save would
// then bring the old license back. No lock covers the read and the save, so two copies that write in the
// same moment can still replace the value of each other.
func (m *LicenseManager) persist() error {
	current, err := m.store.load()
	if err == nil && (current == nil || current.LicenseKey != m.stored.LicenseKey) {
		return nil
	}
	if err == nil {
		err = m.store.save(*m.stored)
	}
	if err != nil {
		m.setState(State{Kind: StateStorageUnavailable, Err: err})
	}

	return err
}

// Every refusal removes the license file, so a reason that this version of the SDK does not know cannot
// leave a file that grants access at the next start. A process limit refuses only this copy of the
// application and not the license.
func (m *LicenseManager) refuse(reason LicenseReason, check *LicenseCheck) error {
	if reason == "" {
		return ErrUnreadableAnswer
	}
	if reason != ReasonProcessLimitReached {
		m.stored.LicenseFile = ""
	}

	var refused *ManagedLicense
	if check != nil {
		if license, err := m.licenseFromCheck(*check, *m.stored); err == nil {
			refused = &license
		}
	}
	// A trial always expires at its expiry date, so the confirmed license shows how the trial ended.
	if refused == nil && reason == ReasonExpired && m.stored.Trial && m.confirmed != nil {
		refused = endedTrial(*m.confirmed)
	}

	if reason != ReasonProcessLimitReached {
		m.stored.Refusal = &storedRefusal{Reason: reason, License: newRefusedLicense(refused)}
	}
	m.schedule.waitsForLease = false
	if err := m.persist(); err != nil {
		return err
	}
	m.setState(refusalState(reason, refused, m.stored.Trial))

	return nil
}

func refusalState(reason LicenseReason, license *ManagedLicense, trial bool) State {
	if reason == ReasonExpired && trial && license != nil {
		return State{Kind: StateTrialEnded, License: license}
	}

	return State{Kind: StateRefused, Reason: reason, License: license}
}

func (m *LicenseManager) storedRefusalState() State {
	refusal := m.stored.Refusal
	if refusal.License == nil {
		return refusalState(refusal.Reason, nil, m.stored.Trial)
	}

	return refusalState(refusal.Reason, &ManagedLicense{
		LicenseKey:   m.stored.LicenseKey,
		User:         m.stored.User,
		ID:           refusal.License.ID,
		Name:         refusal.License.Name,
		Status:       refusal.License.Status,
		Expired:      refusal.License.Expired,
		ExpiresAt:    refusal.License.ExpiresAt,
		Entitlements: refusal.License.Entitlements,
		Limits:       refusal.License.Limits,
		VerifiedAt:   refusal.License.VerifiedAt,
	}, m.stored.Trial)
}

func newRefusedLicense(license *ManagedLicense) *refusedLicense {
	if license == nil {
		return nil
	}

	return &refusedLicense{
		ID:           license.ID,
		Name:         license.Name,
		Status:       license.Status,
		Expired:      license.Expired,
		ExpiresAt:    license.ExpiresAt,
		Entitlements: license.Entitlements,
		Limits:       license.Limits,
		VerifiedAt:   license.VerifiedAt,
	}
}

func (m *LicenseManager) checkStoredFile() fileOutcome {
	if m.algorithm == "" || m.stored.LicenseFile == "" {
		return fileOutcome{}
	}

	contents, err := m.open(*m.stored)
	if errors.Is(err, ErrInvalidLicenseFile) {
		// A damaged file never passes the checks again. Only a new check-out replaces it.
		m.stored.LicenseFile = ""
		_ = m.persist()

		return fileOutcome{}
	}
	if err != nil {
		return fileOutcome{err: err}
	}

	check, err := contents.Check(LicenseFileCheckRequest{Now: m.now(), LatestSeenAt: m.stored.LatestSeenAt})
	if err != nil {
		return fileOutcome{err: err}
	}
	m.stored.LatestSeenAt = check.LatestSeenAt
	m.stored.Trial = contents.License.Trial
	// Seatify signs the license file, so the file decides whether a lease is needed.
	if contents.Heartbeat.Required {
		m.stored.HeartbeatSeconds = int64(contents.Heartbeat.Interval / time.Second)
	}
	if processes := contents.ProcessHeartbeat; processes != nil && processes.Tracked {
		m.stored.ProcessHeartbeatSeconds = int64(processes.Interval / time.Second)
	}
	license := m.licenseFromFile(contents, check)

	return fileOutcome{license: &license, check: check}
}

func (m *LicenseManager) open(license storedLicense) (LicenseFileContents, error) {
	return OpenLicenseFile(OpenLicenseFileRequest{
		LicenseFile:    license.LicenseFile,
		LicenseKey:     license.LicenseKey,
		SigningKeys:    m.signingKeys,
		Algorithm:      m.algorithm,
		DeviceIdentity: m.client.deviceIdentity,
	})
}

func (m *LicenseManager) licenseFromFile(contents LicenseFileContents, check LicenseFileCheck) ManagedLicense {
	return ManagedLicense{
		LicenseKey:           m.stored.LicenseKey,
		User:                 m.stored.User,
		ID:                   contents.License.ID,
		Name:                 contents.License.Name,
		Status:               check.Status,
		Expired:              check.Expired,
		ExpiresAt:            contents.License.ExpiresAt,
		Entitlements:         contents.Entitlements,
		Limits:               contents.Limits,
		VerifiedAt:           contents.Meta.IssuedAt,
		LicenseFileExpiresAt: &contents.Meta.ExpiresAt,
	}
}

func (m *LicenseManager) licenseFromCheck(check LicenseCheck, stored storedLicense) (ManagedLicense, error) {
	if check.License == nil || check.Status == "" {
		return ManagedLicense{}, ErrUnreadableAnswer
	}

	license := ManagedLicense{
		LicenseKey:   stored.LicenseKey,
		User:         stored.User,
		ID:           check.License.ID,
		Name:         check.License.Name,
		Status:       check.Status,
		Expired:      check.Expired,
		ExpiresAt:    check.License.ExpiresAt,
		Entitlements: check.Entitlements,
		Limits:       check.Limits,
		VerifiedAt:   check.SignedAt,
	}
	if m.algorithm != "" && stored.LicenseFile != "" {
		if contents, err := m.open(stored); err == nil {
			license.LicenseFileExpiresAt = &contents.Meta.ExpiresAt
		}
	}

	return license, nil
}

// The result is true when the answer changed a setting. An answer without a license has no settings.
func (l *storedLicense) applySettings(check LicenseCheck) bool {
	if check.License == nil {
		return false
	}

	before := *l
	l.Trial = check.License.Trial
	l.HeartbeatSeconds = 0
	if check.Heartbeat.Required {
		l.HeartbeatSeconds = int64(check.Heartbeat.Interval / time.Second)
	}
	l.ProcessHeartbeatSeconds = 0
	if check.ProcessHeartbeat.Tracked {
		l.ProcessHeartbeatSeconds = int64(check.ProcessHeartbeat.Interval / time.Second)
	}

	return l.Trial != before.Trial || l.HeartbeatSeconds != before.HeartbeatSeconds || l.ProcessHeartbeatSeconds != before.ProcessHeartbeatSeconds
}

func (m *LicenseManager) setState(state State) {
	m.mu.Lock()
	defer m.mu.Unlock()

	isSame := reflect.DeepEqual(m.state, state)
	m.state = state
	m.showStored()
	if isSame {
		return
	}

	for listener := range m.listeners {
		listener.pending = append(listener.pending, state)
		select {
		case listener.wake <- struct{}{}:
		default:
		}
	}
}

func (m *LicenseManager) setStored(stored *storedLicense) {
	m.stored = stored

	m.mu.Lock()
	defer m.mu.Unlock()
	m.showStored()
}

// The stored license cannot be read or written in StateStorageUnavailable, so the license in memory is
// not shown.
func (m *LicenseManager) showStored() {
	m.shownKey, m.shownUser = "", nil
	if m.stored != nil && m.state.Kind != StateStorageUnavailable {
		m.shownKey, m.shownUser = m.stored.LicenseKey, m.stored.User
	}
}

func (m *LicenseManager) setLastError(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.lastError = err
}

func refusalError(reason LicenseReason) error {
	if reason == "" {
		return ErrUnreadableAnswer
	}

	return &LicenseRefusedError{Reason: reason}
}

func normalizedLicenseKey(licenseKey string) string {
	return strings.ToUpper(strings.TrimSpace(licenseKey))
}

func cloneUser(user *LicenseUser) *LicenseUser {
	if user == nil {
		return nil
	}
	clone := *user

	return &clone
}
