package seatify

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const (
	testLicenseKey = "ATLAS-7AB34-BAMJ7-SB9H4-QXJTT"
	testFileKeyID  = "filekey000000001"

	checkOutNotEnabledBody   = `{"valid":false,"reason":"offline_validation_not_enabled","certificate":null,"issued":null,"expires_at":null,"ttl":null}`
	checkOutSuspendedBody    = `{"valid":false,"reason":"suspended","certificate":null,"issued":null,"expires_at":null,"ttl":null}`
	heartbeatRequired        = `"heartbeat":{"required":true,"interval_seconds":3600,"grace_seconds":1800}`
	heartbeatNotRequired     = `"heartbeat":{"required":false,"interval_seconds":null,"grace_seconds":null}`
	processesTracked         = `"process_heartbeat":{"tracked":true,"interval_seconds":300,"grace_seconds":null}`
	processesNotTracked      = `"process_heartbeat":{"tracked":false,"interval_seconds":null,"grace_seconds":null}`
	trialEndedBody           = `{"valid":false,"status":"expired","expired":true,"reason":"expired","license":{"id":"lic00000000000001","name":null,"expires_at":"2027-01-01T00:00:00Z","activated_at":"2026-12-18T00:00:00Z","trial":true},"entitlements":[],"limits":{"max_devices":1,"max_seats":null,"max_processes":null},"device":{"id":"dev00000000000001","expires_at":null},"heartbeat":{"required":false,"interval_seconds":null,"grace_seconds":null},"process":null,"process_heartbeat":{"tracked":false,"interval_seconds":null,"grace_seconds":null}}`
	trialExpiresAtText       = "2027-01-29T08:00:00Z"
	validBodyLicenseExpiry   = `"expires_at":"2026-12-20T00:00:00Z","activated_at":"2026-01-22T01:50:56Z"}`
	suspendedBodyLicenseTail = `"activated_at":null}`
)

var (
	untrackedValidBody = strings.NewReplacer(heartbeatRequired, heartbeatNotRequired, processesTracked, processesNotTracked).Replace(validBody)
	heartbeatBody      = strings.Replace(validBody, processesTracked, processesNotTracked, 1)
	processOnlyBody    = strings.Replace(validBody, heartbeatRequired, heartbeatNotRequired, 1)
	processSpawnedBody = strings.Replace(spawnedBody, heartbeatRequired, heartbeatNotRequired, 1)
	trialValidBody     = strings.Replace(untrackedValidBody, validBodyLicenseExpiry, `"expires_at":"`+trialExpiresAtText+`","activated_at":"2027-01-15T08:00:00Z","trial":true}`, 1)
	trialSuspendedBody = strings.Replace(suspendedBody, suspendedBodyLicenseTail, `"activated_at":null,"trial":true}`, 1)

	testUser       = &LicenseUser{ExternalRef: "user-42", Email: "anna@example.com"}
	trialExpiresAt = time.Date(2027, 1, 29, 8, 0, 0, 0, time.UTC)
	errStoreFails  = errors.New("the test store fails")
	errOffline     = errors.New("the test has no network")
)

func refusedBody(reason LicenseReason) string {
	return strings.Replace(suspendedBody, `"reason":"suspended"`, `"reason":"`+string(reason)+`"`, 1)
}

func trialStartBody(check string) string {
	return strings.TrimSuffix(check, "}") + `,"key":"` + testLicenseKey + `"}`
}

func checkOutBody(licenseFile string) string {
	body, _ := json.Marshal(map[string]any{
		"valid": true, "reason": nil, "certificate": licenseFile,
		"issued": "2027-01-15T08:00:00Z", "expires_at": "2027-02-14T08:00:00Z", "ttl": 2592000,
	})
	return string(body)
}

// The builder makes license files the way the API does, so a test can change one part of a file.
type testLicenseFile struct {
	issued           string
	expiry           string
	fingerprint      string
	licenseKey       string
	licenseExpiresAt string
	trial            bool
	heartbeat        string
	processHeartbeat string
	algorithm        LicenseFileAlgorithm
	strategy         ExpirationStrategy
	gracePeriod      time.Duration
	isDamaged        bool
}

func (f testLicenseFile) build() string {
	orDefault := func(value, other string) string {
		if value == "" {
			return other
		}
		return value
	}
	hash := func(value string) string {
		sum := sha256.Sum256([]byte(value))
		return hex.EncodeToString(sum[:])
	}

	var scope any
	if f.fingerprint != "" {
		scope = map[string]any{"fingerprint_hash": hash(f.fingerprint)}
	}
	licenseKey := orDefault(f.licenseKey, testLicenseKey)
	var gracePeriodSeconds any
	if f.gracePeriod > 0 {
		gracePeriodSeconds = int(f.gracePeriod / time.Second)
	}
	contents := map[string]any{
		"meta": map[string]any{
			"issued": orDefault(f.issued, "2027-01-15T08:00:00Z"), "expiry": orDefault(f.expiry, "2027-02-14T08:00:00Z"),
			"ttl": 2592000, "scope": scope,
		},
		"license": map[string]any{
			"id": "lic00000000000001", "name": "ATLAS Perpetual Desktop #0016", "key_hash": hash(licenseKey),
			"expires_at": orDefault(f.licenseExpiresAt, "2027-06-01T00:00:00Z"), "activated_at": "2026-01-29T01:41:17Z",
			"status": "active", "expired": false, "trial": f.trial,
		},
		"limits":       map[string]any{"max_devices": 6, "max_seats": nil, "max_processes": 1},
		"entitlements": []Entitlement{{Code: "API_ACCESS", Name: "API Access"}, {Code: "AUDIT_LOG", Name: "Audit Log"}},
		"heartbeat":    json.RawMessage(orDefault(f.heartbeat, `{"required":false,"interval_seconds":null,"grace_seconds":null}`)),
		"expiration":   map[string]any{"strategy": orDefault(string(f.strategy), "expire"), "grace_period_seconds": gracePeriodSeconds},
	}
	// A file from an older License API does not have this field.
	if f.processHeartbeat != "" {
		contents["process_heartbeat"] = json.RawMessage(f.processHeartbeat)
	}
	encodedContents, _ := json.Marshal(contents)

	encode := base64.StdEncoding.EncodeToString
	encoded := encode(encodedContents)
	algorithm := f.algorithm
	if algorithm == "" {
		algorithm = LicenseFilePlain
	}
	if algorithm == LicenseFileEncrypted {
		material := licenseKey
		if f.fingerprint != "" {
			material += hash(f.fingerprint)
		}
		key := sha256.Sum256([]byte(material))
		block, _ := aes.NewCipher(key[:])
		gcm, _ := cipher.NewGCM(block)
		nonce := make([]byte, gcm.NonceSize())
		sealed := gcm.Seal(nil, nonce, encodedContents, nil)
		tagStart := len(sealed) - gcm.Overhead()
		encoded = encode(sealed[:tagStart]) + "." + encode(nonce) + "." + encode(sealed[tagStart:])
	}

	signature := encode(ed25519.Sign(newTestKey(2), []byte("license/"+encoded)))
	if f.isDamaged {
		signature = "AAAA"
	}
	envelope, _ := json.Marshal(map[string]string{"enc": encoded, "sig": signature, "alg": string(algorithm), "kid": testFileKeyID})

	return "-----BEGIN SEATIFY LICENSE FILE-----\n" + encode(envelope) + "\n-----END SEATIFY LICENSE FILE-----"
}

type memoryStore struct {
	mu        sync.Mutex
	value     []byte
	loadErr   error
	saveErr   error
	deleteErr error
}

func (s *memoryStore) Load() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadErr != nil {
		return nil, s.loadErr
	}
	return slices.Clone(s.value), nil
}

func (s *memoryStore) Save(value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saveErr != nil {
		return s.saveErr
	}
	s.value = slices.Clone(value)
	return nil
}

func (s *memoryStore) Delete() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deleteErr != nil {
		return s.deleteErr
	}
	s.value = nil
	return nil
}

// The clock follows the time of the synctest bubble. The method set changes only the clock of the device,
// as a user does. The method advance also moves the uptime but no timer, as a device that sleeps does.
type testClock struct {
	mu      sync.Mutex
	started time.Time
	slept   time.Duration
	offset  time.Duration
}

func (c *testClock) now() time.Time {
	return testNow.Add(c.uptime() + c.offsetOfDevice())
}

func (c *testClock) offsetOfDevice() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.offset
}

func (c *testClock) uptime() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Since(c.started) + c.slept
}

func (c *testClock) set(date time.Time) {
	offset := date.Sub(testNow) - c.uptime()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.offset = offset
}

func (c *testClock) advance(duration time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.slept += duration
}

// Each endpoint has its own answer, and a test can change an answer between two calls. An endpoint
// without an answer has no network.
type routingTransport struct {
	server *testServer
	clock  *testClock

	mu          sync.Mutex
	answers     map[string]string
	delays      map[string]time.Duration
	retryAfters map[string]string
	paths       []string
	times       []time.Duration
	keys        []string
}

func (r *routingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	path := strings.TrimPrefix(strings.TrimPrefix(req.URL.Path, "/v1/"), "licenses/")
	content, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	var body struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(content, &body); err != nil {
		return nil, err
	}

	r.mu.Lock()
	r.paths = append(r.paths, path)
	r.times = append(r.times, r.clock.uptime())
	r.keys = append(r.keys, body.Key)
	answer, delay, retryAfter := r.answers[path], r.delays[path], r.retryAfters[path]
	r.mu.Unlock()

	select {
	case <-time.After(delay):
	case <-req.Context().Done():
		return nil, req.Context().Err()
	}
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	if retryAfter != "" {
		return newTestResponse(req, http.StatusTooManyRequests, http.Header{"Retry-After": {retryAfter}}, ""), nil
	}
	if answer == "" {
		return nil, errOffline
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.server.body = answer
	return r.server.answer(req)
}

func (r *routingTransport) set(path, answer string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answers[path] = answer
	delete(r.retryAfters, path)
}

func (r *routingTransport) limit(path, retryAfter string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.retryAfters[path] = retryAfter
}

func (r *routingTransport) goOffline() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answers = map[string]string{}
	r.retryAfters = map[string]string{}
}

func (r *routingTransport) sentPaths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.paths)
}

type managerTest struct {
	t         *testing.T
	transport *routingTransport
	store     *memoryStore
	clock     *testClock
	algorithm LicenseFileAlgorithm

	refreshInterval time.Duration
	retryInterval   time.Duration
	managers        []*LicenseManager
}

// The test runs in a bubble of synctest, so the schedule and every wait are exact.
func runManagerTest(t *testing.T, test func(h *managerTest)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		clock := &testClock{started: time.Now()}
		server := newTestServer("")
		server.changeSigning = func(s *signing) { s.date = testNow.Add(clock.uptime()) }
		h := &managerTest{
			t: t,
			transport: &routingTransport{
				server: server, clock: clock, delays: map[string]time.Duration{}, retryAfters: map[string]string{},
				answers: map[string]string{
					"claim": untrackedValidBody, "validate": untrackedValidBody,
					"check-out": checkOutBody(testLicenseFile{}.build()), "release": releasedBody,
				},
			},
			store:           &memoryStore{},
			clock:           clock,
			algorithm:       LicenseFilePlain,
			refreshInterval: defaultRefreshInterval,
			retryInterval:   defaultRetryInterval,
		}
		// A bubble must not end before its goroutines. The time is not real, so this wait takes no time.
		defer func() {
			for _, manager := range h.managers {
				manager.Stop(context.Background())
			}
			time.Sleep(time.Hour)
			synctest.Wait()
		}()
		test(h)
	})
}

func (h *managerTest) manager() *LicenseManager {
	h.t.Helper()
	config := h.transport.server.config()
	config.HTTPClient = &http.Client{Transport: h.transport}
	config.MaxClockSkew = 0
	signingKeys := map[string]string{
		testKeyID:     encodedPublicKey(h.transport.server.key),
		testFileKeyID: encodedPublicKey(newTestKey(2)),
	}
	manager := newLicenseManager(newTestClient(h.t, config), LicenseManagerConfig{
		SigningKeys:          signingKeys,
		LicenseFileAlgorithm: h.algorithm,
		Store:                h.store,
		RefreshInterval:      h.refreshInterval,
		RetryInterval:        h.retryInterval,
	}, h.clock)
	h.managers = append(h.managers, manager)
	return manager
}

func (h *managerTest) waitUntil(uptime time.Duration) {
	h.t.Helper()
	remaining := uptime - h.clock.uptime()
	if remaining < 0 {
		h.t.Fatalf("The test is already at %v.", h.clock.uptime())
	}
	time.Sleep(remaining)
	synctest.Wait()
}

func (h *managerTest) startedManager() *LicenseManager {
	h.t.Helper()
	manager := h.manager()
	manager.Start(h.t.Context())
	return manager
}

func (h *managerTest) save(license storedLicense) {
	h.t.Helper()
	if license.LicenseKey == "" {
		license.LicenseKey = testLicenseKey
	}
	if license.User == nil {
		license.User = testUser
	}
	if license.LatestSeenAt.IsZero() {
		license.LatestSeenAt = testNow
	}
	if err := (licenseStore{values: h.store}).save(license); err != nil {
		h.t.Fatal(err)
	}
}

func (h *managerTest) stored() storedLicense {
	h.t.Helper()
	license, err := (licenseStore{values: h.store}).load()
	if err != nil {
		h.t.Fatal(err)
	}
	if license == nil {
		h.t.Fatal("No license is stored.")
	}
	return *license
}

func (h *managerTest) expectNothingStored() {
	h.t.Helper()
	if h.store.value != nil {
		h.t.Errorf("The stored value is %s.", h.store.value)
	}
}

func (h *managerTest) expectPaths(expected ...string) {
	h.t.Helper()
	if paths := h.transport.sentPaths(); !slices.Equal(paths, expected) {
		h.t.Errorf("The requests are %v.", paths)
	}
}

// Each expected request has its path and the uptime of its sending, such as "validate 1h0m0s".
func (h *managerTest) expectRequests(expected ...string) {
	h.t.Helper()
	h.transport.mu.Lock()
	defer h.transport.mu.Unlock()
	var requests []string
	for i, path := range h.transport.paths {
		requests = append(requests, path+" "+h.transport.times[i].String())
	}
	if !slices.Equal(requests, expected) {
		h.t.Errorf("The requests are %q.", requests)
	}
}

func (h *managerTest) expectNoError(err error) {
	h.t.Helper()
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *managerTest) expectError(err, expected error) {
	h.t.Helper()
	if !errors.Is(err, expected) {
		h.t.Errorf("The error is %v.", err)
	}
}

func (h *managerTest) expectRefusalError(err error, reason LicenseReason) {
	h.t.Helper()
	var refused *LicenseRefusedError
	if !errors.Is(err, ErrLicenseRefused) || !errors.As(err, &refused) || refused.Reason != reason {
		h.t.Errorf("The error is %v.", err)
	}
}

func (h *managerTest) expectKind(manager *LicenseManager, kind StateKind) State {
	h.t.Helper()
	state := manager.State()
	if state.Kind != kind {
		h.t.Fatalf("The state is %+v.", state)
	}
	if grants := kind == StateLicensed || kind == StateTrial; state.GrantsAccess() != grants || grants && state.License == nil {
		h.t.Fatalf("The access of the state %+v is wrong.", state)
	}
	return state
}

func (h *managerTest) expectRefused(manager *LicenseManager, reason LicenseReason) State {
	h.t.Helper()
	state := h.expectKind(manager, StateRefused)
	if state.Reason != reason {
		h.t.Fatalf("The reason is %s.", state.Reason)
	}
	return state
}

func (h *managerTest) expectUnverified(manager *LicenseManager, err error) {
	h.t.Helper()
	h.expectError(h.expectKind(manager, StateUnverified).Err, err)
}

func (h *managerTest) expectTime(actual *time.Time, expected time.Time) {
	h.t.Helper()
	if actual == nil || !actual.Equal(expected) {
		h.t.Errorf("The time is %v.", actual)
	}
}
