package seatify

import (
	"errors"
	"fmt"
	"time"
)

// Test for these errors with [errors.Is]. The text of an error is written for developers, such as
// for a log. Show the users of the application your own message for each error.
var (
	// ErrInvalidSigningKey means that an embedded signing key is not a Base64 Ed25519 public key,
	// or that SigningKeyID names no embedded key. [InvalidSigningKeyError] has the key ID.
	ErrInvalidSigningKey = errors.New("seatify: the embedded signing key is not valid")

	// ErrInvalidRequest means that the API answered with the status 400.
	// [InvalidRequestError] has the message and the fields.
	ErrInvalidRequest = errors.New("seatify: the request is not valid")

	// ErrInvalidPublishableKey means that the License API answered with the status 401. The
	// publishable key is missing, deleted or not valid.
	ErrInvalidPublishableKey = errors.New("seatify: the publishable key is not valid")

	// ErrInvalidLicenseKey means that the Distribution API answered with the status 401. The license
	// key is not known, or the product is licensed and the request has no license key.
	ErrInvalidLicenseKey = errors.New("seatify: the license key is missing or not valid")

	// ErrProductNotFound means that no product has the product ID of the [DistributionClient].
	ErrProductNotFound = errors.New("seatify: the product was not found")

	// ErrRateLimited means that the API answered with the status 429. The application sent too
	// many requests. [RateLimitedError] has the time to wait.
	ErrRateLimited = errors.New("seatify: there are too many requests")

	// ErrUnexpectedStatus means that the API answered with a status that the client does not
	// expect, such as 500. [UnexpectedStatusError] has the status.
	ErrUnexpectedStatus = errors.New("seatify: the API answered with an unexpected status")

	// ErrInvalidSignature means that the answer has no valid signature. Something changed the
	// answer on the way, or no embedded key has the key ID of the signature. Handle the answer as
	// if the API could not be reached.
	ErrInvalidSignature = errors.New("seatify: the answer has no valid signature")

	// ErrClockMismatch means that the signed date of the answer is too far from the clock of the
	// device. A client returns this error only when the application sets MaxClockSkew.
	// [ClockMismatchError] has the signed date.
	ErrClockMismatch = errors.New("seatify: the clock of this device is not correct")

	// ErrUnreadableAnswer means that the signature is valid, but the body is not the JSON that the
	// client expects.
	ErrUnreadableAnswer = errors.New("seatify: the answer cannot be read")

	// ErrNetwork means that the request did not reach the API, or that the answer did not arrive.
	// [NetworkError] has the cause.
	ErrNetwork = errors.New("seatify: the API cannot be reached")

	// ErrFingerprintUnavailable means that the hardware ID of the device cannot be read, such as in
	// a container without a machine ID. Set a [Device] with your own fingerprint for such a device.
	// [FingerprintUnavailableError] has the cause.
	ErrFingerprintUnavailable = errors.New("seatify: the fingerprint of this device cannot be read")

	// ErrInvalidLicenseFile means that the license file failed a check. The file is damaged or
	// changed, no embedded key has its key ID, it has another algorithm, or it is for another license
	// or another device. Remove the stored file, and ask the user to connect to the internet.
	ErrInvalidLicenseFile = errors.New("seatify: the license file is not valid")

	// ErrLicenseFileExpired means that the lifetime of the license file has ended. Ask the user to
	// connect to the internet. The next check-out gives a new file. [LicenseFileExpiredError] has the
	// end of the lifetime.
	ErrLicenseFileExpired = errors.New("seatify: the license file has expired")

	// ErrClockMovedBack means that the clock of the device shows a time that is earlier than a time
	// that the application has already read. Do not use the license file until the clock is correct
	// or the License API can be reached. [ClockMovedBackError] has that time.
	ErrClockMovedBack = errors.New("seatify: the clock of this device was moved back")

	// ErrInvalidArtifact means that a downloaded file is not the file of the release, or that no
	// embedded key has the key ID of its signature. Delete the file, and do not install it.
	ErrInvalidArtifact = errors.New("seatify: the downloaded file is not valid")

	// ErrStorageUnavailable means that the stored license of a [LicenseManager] cannot be read, written
	// or deleted. [StorageUnavailableError] has the cause.
	ErrStorageUnavailable = errors.New("seatify: the stored license cannot be read or written")

	// ErrLicenseRefused means that Seatify refused a call of a [LicenseManager].
	// [LicenseRefusedError] has the reason.
	ErrLicenseRefused = errors.New("seatify: the license was refused")

	// ErrLicenseAlreadyStored means that the [LicenseManager] already stores a license. Call
	// [LicenseManager.Release] or [LicenseManager.Forget] first.
	ErrLicenseAlreadyStored = errors.New("seatify: a license is already stored")
)

// InvalidSigningKeyError is the [ErrInvalidSigningKey] of one key.
type InvalidSigningKeyError struct {
	KeyID string
}

func (e *InvalidSigningKeyError) Error() string {
	return fmt.Sprintf("seatify: the embedded signing key %q is not valid", e.KeyID)
}

func (e *InvalidSigningKeyError) Is(target error) bool {
	return target == ErrInvalidSigningKey
}

// InvalidRequestError is an [ErrInvalidRequest] with the answer of the API.
type InvalidRequestError struct {
	Message string

	// Fields maps the name of each field that is not valid to a message. A field of a nested
	// object has a path, such as device.fingerprint. The map is empty when no field is wrong, such
	// as when the signing key is not known.
	Fields map[string]string
}

func (e *InvalidRequestError) Error() string {
	if len(e.Fields) == 0 {
		return fmt.Sprintf("%v: %s", ErrInvalidRequest, e.Message)
	}

	return fmt.Sprintf("%v: %s %v", ErrInvalidRequest, e.Message, e.Fields)
}

func (e *InvalidRequestError) Is(target error) bool {
	return target == ErrInvalidRequest
}

// RateLimitedError is an [ErrRateLimited] with the time to wait.
type RateLimitedError struct {
	// RetryAfter is zero when the answer does not say how long to wait.
	RetryAfter time.Duration
}

func (e *RateLimitedError) Error() string {
	if e.RetryAfter == 0 {
		return ErrRateLimited.Error()
	}

	return fmt.Sprintf("%v: try again after %v", ErrRateLimited, e.RetryAfter)
}

func (e *RateLimitedError) Is(target error) bool {
	return target == ErrRateLimited
}

// UnexpectedStatusError is an [ErrUnexpectedStatus] with the answer of the API.
type UnexpectedStatusError struct {
	StatusCode int
	Message    string
}

func (e *UnexpectedStatusError) Error() string {
	return fmt.Sprintf("%v: %d %s", ErrUnexpectedStatus, e.StatusCode, e.Message)
}

func (e *UnexpectedStatusError) Is(target error) bool {
	return target == ErrUnexpectedStatus
}

// ClockMismatchError is an [ErrClockMismatch] with the signed date of the answer.
type ClockMismatchError struct {
	SignedAt time.Time
}

func (e *ClockMismatchError) Error() string {
	return fmt.Sprintf("%v: the answer was signed at %s", ErrClockMismatch, e.SignedAt.Format(time.RFC3339))
}

func (e *ClockMismatchError) Is(target error) bool {
	return target == ErrClockMismatch
}

// NetworkError is an [ErrNetwork] with its cause. [errors.Is] also finds the cause, such as
// [context.Canceled].
type NetworkError struct {
	Err error
}

func (e *NetworkError) Error() string {
	return fmt.Sprintf("%v: %v", ErrNetwork, e.Err)
}

func (e *NetworkError) Is(target error) bool {
	return target == ErrNetwork
}

func (e *NetworkError) Unwrap() error {
	return e.Err
}

// FingerprintUnavailableError is an [ErrFingerprintUnavailable] with its cause.
type FingerprintUnavailableError struct {
	Err error
}

func (e *FingerprintUnavailableError) Error() string {
	return fmt.Sprintf("%v: %v", ErrFingerprintUnavailable, e.Err)
}

func (e *FingerprintUnavailableError) Is(target error) bool {
	return target == ErrFingerprintUnavailable
}

func (e *FingerprintUnavailableError) Unwrap() error {
	return e.Err
}

// LicenseFileExpiredError is an [ErrLicenseFileExpired] with the end of the lifetime of the file.
type LicenseFileExpiredError struct {
	ExpiresAt time.Time
}

func (e *LicenseFileExpiredError) Error() string {
	return fmt.Sprintf("%v: its lifetime ended at %s", ErrLicenseFileExpired, e.ExpiresAt.Format(time.RFC3339))
}

func (e *LicenseFileExpiredError) Is(target error) bool {
	return target == ErrLicenseFileExpired
}

// ClockMovedBackError is an [ErrClockMovedBack] with the time that the clock is compared with.
type ClockMovedBackError struct {
	// LatestSeenAt is the latest time that the application has read, or the issue time of the license
	// file when that is later.
	LatestSeenAt time.Time
}

func (e *ClockMovedBackError) Error() string {
	return fmt.Sprintf("%v: the latest known time is %s", ErrClockMovedBack, e.LatestSeenAt.Format(time.RFC3339))
}

func (e *ClockMovedBackError) Is(target error) bool {
	return target == ErrClockMovedBack
}

// StorageUnavailableError is an [ErrStorageUnavailable] with its cause, such as [io/fs.ErrPermission].
type StorageUnavailableError struct {
	Err error
}

func (e *StorageUnavailableError) Error() string {
	return fmt.Sprintf("%v: %v", ErrStorageUnavailable, e.Err)
}

func (e *StorageUnavailableError) Is(target error) bool {
	return target == ErrStorageUnavailable
}

func (e *StorageUnavailableError) Unwrap() error {
	return e.Err
}

// LicenseRefusedError is an [ErrLicenseRefused] with the reason.
type LicenseRefusedError struct {
	Reason LicenseReason
}

func (e *LicenseRefusedError) Error() string {
	return fmt.Sprintf("%v: %s", ErrLicenseRefused, e.Reason)
}

func (e *LicenseRefusedError) Is(target error) bool {
	return target == ErrLicenseRefused
}
