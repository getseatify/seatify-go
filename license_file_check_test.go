package seatify

import (
	"errors"
	"strings"
	"testing"
	"time"
)

var (
	fileIssuedAt     = time.Date(2027, 1, 15, 8, 0, 0, 0, time.UTC)
	fileExpiresAt    = time.Date(2027, 2, 14, 8, 0, 0, 0, time.UTC)
	licenseExpiresAt = time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
)

const day = 24 * time.Hour

func testContents(strategy ExpirationStrategy, gracePeriod time.Duration) LicenseFileContents {
	return LicenseFileContents{
		Meta:       LicenseFileMeta{IssuedAt: fileIssuedAt, ExpiresAt: fileExpiresAt},
		License:    LicenseFileLicense{ExpiresAt: &licenseExpiresAt},
		Expiration: LicenseFileExpiration{Strategy: strategy, GracePeriod: gracePeriod},
	}
}

func TestLicenseFileCheckWorksOutTheStatus(t *testing.T) {
	withoutExpiry := testContents(StrategyExpire, 0)
	withoutExpiry.License.ExpiresAt = nil

	active := LicenseFileCheck{Valid: true, Status: StatusActive}
	grace := LicenseFileCheck{Valid: true, Status: StatusGrace}
	expired := LicenseFileCheck{Status: StatusExpired, Expired: true, Reason: ReasonExpired}
	expiredWithAccess := LicenseFileCheck{Valid: true, Status: StatusExpired, Expired: true}

	tests := []struct {
		name         string
		contents     LicenseFileContents
		now          time.Time
		latestSeenAt time.Time
		expected     LicenseFileCheck
		expectedSeen time.Time
	}{
		{name: "a license with no expiry", contents: withoutExpiry, now: fileIssuedAt.Add(day), expected: active},
		{name: "the last moment of the file", contents: withoutExpiry, now: fileExpiresAt, expected: active},
		{name: "before the expiry", contents: testContents(StrategyExpire, 0), now: licenseExpiresAt.Add(-time.Second), expected: active},
		{name: "in the grace period", contents: testContents(StrategyExpire, 7*day), now: licenseExpiresAt, expected: grace},
		{name: "after the grace period", contents: testContents(StrategyExpire, 7*day), now: licenseExpiresAt.Add(7 * day), expected: expired},
		{name: "Expire", contents: testContents(StrategyExpire, 0), now: licenseExpiresAt, expected: expired},
		{name: "Keep access", contents: testContents(StrategyKeepAccess, 0), now: licenseExpiresAt, expected: expiredWithAccess},
		{name: "Perpetual fallback", contents: testContents(StrategyPerpetualFallback, 0), now: licenseExpiresAt, expected: expiredWithAccess},
		{name: "a new rule", contents: testContents("a_new_rule", 0), now: licenseExpiresAt, expected: expired},
		{
			name: "a clock that is a little behind the latest seen time", contents: testContents(StrategyExpire, 0),
			now: fileIssuedAt.Add(day - 5*time.Minute), latestSeenAt: fileIssuedAt.Add(day),
			expected: active, expectedSeen: fileIssuedAt.Add(day),
		},
		{
			name: "a clock that is a little behind the issue time", contents: testContents(StrategyExpire, 0),
			now: fileIssuedAt.Add(-10 * time.Second), expected: active, expectedSeen: fileIssuedAt,
		},
		{
			name: "a latest seen time before the issue time", contents: testContents(StrategyExpire, 0),
			now: fileIssuedAt.Add(-10 * time.Second), latestSeenAt: fileIssuedAt.Add(-day), expected: active, expectedSeen: fileIssuedAt,
		},
		{
			name: "a latest seen time after the expiry", contents: testContents(StrategyExpire, 0),
			now: licenseExpiresAt.Add(-time.Minute), latestSeenAt: licenseExpiresAt.Add(time.Minute),
			expected: expired, expectedSeen: licenseExpiresAt.Add(time.Minute),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			test.expected.LatestSeenAt = test.now
			if !test.expectedSeen.IsZero() {
				test.expected.LatestSeenAt = test.expectedSeen
			}

			check, err := test.contents.Check(LicenseFileCheckRequest{Now: test.now, LatestSeenAt: test.latestSeenAt})
			if err != nil {
				t.Fatal(err)
			}
			if check != test.expected {
				t.Errorf("The answer is %+v.", check)
			}
		})
	}
}

func TestExpiredLicenseFileIsRefused(t *testing.T) {
	for name, request := range map[string]LicenseFileCheckRequest{
		"the clock is after the lifetime":            {Now: fileExpiresAt.Add(time.Second)},
		"the latest seen time is after the lifetime": {Now: fileExpiresAt.Add(-time.Minute), LatestSeenAt: fileExpiresAt.Add(time.Minute)},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := testContents(StrategyKeepAccess, 0).Check(request)

			var expired *LicenseFileExpiredError
			if !errors.Is(err, ErrLicenseFileExpired) || !errors.As(err, &expired) || !expired.ExpiresAt.Equal(fileExpiresAt) {
				t.Errorf("The error is %v.", err)
			}
		})
	}
}

func TestClockThatMovedBackIsRefused(t *testing.T) {
	seen := fileIssuedAt.Add(day)
	for name, test := range map[string]struct {
		request  LicenseFileCheckRequest
		expected time.Time
	}{
		"before the latest seen time": {request: LicenseFileCheckRequest{Now: seen.Add(-301 * time.Second), LatestSeenAt: seen}, expected: seen},
		"before the issue time":       {request: LicenseFileCheckRequest{Now: fileIssuedAt.Add(-301 * time.Second)}, expected: fileIssuedAt},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := testContents(StrategyExpire, 0).Check(test.request)

			var movedBack *ClockMovedBackError
			if !errors.Is(err, ErrClockMovedBack) || !errors.As(err, &movedBack) || !movedBack.LatestSeenAt.Equal(test.expected) {
				t.Errorf("The error is %v.", err)
			}
		})
	}
}

func TestLicenseFileCheckUsesTheClockOfTheDeviceWithoutItsMonotonicPart(t *testing.T) {
	contents := testContents(StrategyExpire, 0)
	contents.Meta.IssuedAt = time.Now().Add(-time.Hour)
	contents.Meta.ExpiresAt = time.Now().Add(time.Hour)
	contents.License.ExpiresAt = nil

	check, err := contents.Check(LicenseFileCheckRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(check.LatestSeenAt).Abs() > time.Minute {
		t.Errorf("The latest seen time is %v.", check.LatestSeenAt)
	}
	if strings.Contains(check.LatestSeenAt.String(), "m=") {
		t.Errorf("The latest seen time has a monotonic part: %v.", check.LatestSeenAt)
	}
}

func TestEmptyContentsGrantNoAccess(t *testing.T) {
	check, err := LicenseFileContents{}.Check(LicenseFileCheckRequest{})
	if err == nil || check.Valid {
		t.Errorf("The answer is %+v with the error %v.", check, err)
	}
}
