package seatify

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

// Store keeps the license of a [LicenseManager] on the device. The default store is a file that only
// the user can read. Write your own type to keep the license in another place, such as a keychain.
//
// One store holds the license of one product. Two copies of the application can use the store at the
// same time, so a load must never return a part of a value.
type Store interface {
	// Load returns the stored value. It returns nil and no error when no value is stored.
	Load() ([]byte, error)

	// Save replaces the stored value. The value contains the license key, so other users of the device
	// must not be able to read it.
	Save(value []byte) error

	// Delete removes the stored value. It returns no error when no value is stored.
	Delete() error
}

// A keychain needs cgo or another program on macOS, and a server or a container has no keychain.
type fileStore struct {
	dir       string
	productID string
}

func (s fileStore) path() (string, error) {
	dir := s.dir
	if dir == "" {
		parent, err := userStoreDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(parent, "seatify")
	}

	return filepath.Join(dir, "license."+url.PathEscape(s.productID)+".json"), nil
}

func (s fileStore) Load() ([]byte, error) {
	path, err := s.path()
	if err != nil {
		return nil, err
	}

	var value []byte
	err = retryWhileInUse(func() (err error) {
		value, err = os.ReadFile(path)
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	return value, err
}

// The new value is written to another file, which then replaces the stored file in one step. A crash
// during the write, or another copy of the application, therefore never leaves a part of a value.
func (s fileStore) Save(value []byte) error {
	path, err := s.path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}

	file, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, err = file.Write(value)
	if err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err == nil {
		err = retryWhileInUse(func() error { return os.Rename(file.Name(), path) })
	}
	if err != nil {
		return errors.Join(err, os.Remove(file.Name()))
	}

	return nil
}

func (s fileStore) Delete() error {
	path, err := s.path()
	if err != nil {
		return err
	}

	err = retryWhileInUse(func() error { return os.Remove(path) })
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	return err
}

const storedLicenseVersion = 1

type storedLicense struct {
	Version      int          `json:"version"`
	LicenseKey   string       `json:"license_key"`
	User         *LicenseUser `json:"user,omitempty"`
	LatestSeenAt time.Time    `json:"latest_seen_at"`
	LicenseFile  string       `json:"license_file,omitempty"`

	// A license file has the heartbeat settings and the process settings of the policy, and they replace the
	// stored intervals. The manager still stores the intervals, because a file from an older License API has no
	// process settings. A validation can also show new settings before the check-out of a new file succeeds.
	HeartbeatSeconds        int64 `json:"heartbeat_seconds,omitempty"`
	ProcessHeartbeatSeconds int64 `json:"process_heartbeat_seconds,omitempty"`

	// The License API refuses the release of a trial license, so the manager must know a trial without a
	// request.
	Trial bool `json:"trial,omitempty"`

	// A start without a network shows the last refusal again. A refusal only denies access, so a changed
	// file cannot grant access through it.
	Refusal *storedRefusal `json:"refusal,omitempty"`

	// A newer version of the SDK can store fields that this version does not know. A save keeps them.
	unknownFields map[string]json.RawMessage
}

type storedRefusal struct {
	Reason  LicenseReason   `json:"reason"`
	License *refusedLicense `json:"license,omitempty"`
}

// The license key and the user of a refused license are those of the stored license.
type refusedLicense struct {
	ID           string        `json:"id"`
	Name         string        `json:"name,omitempty"`
	Status       LicenseStatus `json:"status"`
	Expired      bool          `json:"expired"`
	ExpiresAt    *time.Time    `json:"expires_at,omitempty"`
	Entitlements []Entitlement `json:"entitlements"`
	Limits       Limits        `json:"limits"`
	VerifiedAt   time.Time     `json:"verified_at"`
}

var storedLicenseFields = []string{
	"version", "license_key", "user", "latest_seen_at", "license_file", "heartbeat_seconds",
	"process_heartbeat_seconds", "trial", "refusal",
}

type licenseStore struct {
	values Store
}

func (s licenseStore) load() (*storedLicense, error) {
	value, err := s.values.Load()
	if err != nil {
		return nil, &StorageUnavailableError{Err: err}
	}
	if value == nil {
		return nil, nil
	}

	var license storedLicense
	if err := json.Unmarshal(value, &license); err != nil {
		return nil, &StorageUnavailableError{Err: fmt.Errorf("the stored license is not valid JSON: %w", err)}
	}
	// A newer version of the SDK raises the version only for a change that this version must not read.
	if license.Version != storedLicenseVersion {
		return nil, &StorageUnavailableError{Err: fmt.Errorf("the stored license has the unknown version %d", license.Version)}
	}
	if license.LicenseKey == "" {
		return nil, &StorageUnavailableError{Err: errors.New("the stored license has no license key")}
	}

	if err := json.Unmarshal(value, &license.unknownFields); err != nil {
		return nil, &StorageUnavailableError{Err: err}
	}
	for _, name := range storedLicenseFields {
		delete(license.unknownFields, name)
	}

	return &license, nil
}

func (s licenseStore) save(license storedLicense) error {
	license.Version = storedLicenseVersion
	value, err := json.Marshal(license)
	if err != nil {
		return &StorageUnavailableError{Err: err}
	}

	if len(license.unknownFields) > 0 {
		fields := maps.Clone(license.unknownFields)
		if err := json.Unmarshal(value, &fields); err != nil {
			return &StorageUnavailableError{Err: err}
		}
		if value, err = json.Marshal(fields); err != nil {
			return &StorageUnavailableError{Err: err}
		}
	}

	if err := s.values.Save(value); err != nil {
		return &StorageUnavailableError{Err: err}
	}

	return nil
}

func (s licenseStore) delete() error {
	if err := s.values.Delete(); err != nil {
		return &StorageUnavailableError{Err: err}
	}

	return nil
}
