package seatify

import (
	"context"
	"net/http"
	"time"
)

// CheckOutRequest is the request of [LicenseClient.CheckOut]. LicenseKey is required.
type CheckOutRequest struct {
	// LicenseKey is the license key that the device claimed.
	LicenseKey string

	// Device is the device of the file. The client uses its DeviceIdentity when Device is nil.
	Device *Device
}

// LicenseCheckOut is the answer of [LicenseClient.CheckOut].
//
// Decide on Valid. When Valid is true, store LicenseFile on the device next to the license key, and
// replace the stored file. Open the stored file with [OpenLicenseFile] when the License API cannot be
// reached.
type LicenseCheckOut struct {
	// Valid is true when Seatify issued a license file.
	Valid bool

	// Reason is the cause when Valid is false. It is empty when Valid is true.
	//
	// After [ReasonSuspended] or [ReasonExpired], remove the stored license file. After
	// [ReasonNotClaimed], claim the license again and check out again.
	Reason LicenseReason

	// LicenseFile is the license file. It is empty when Valid is false. The file is text that starts
	// with the line "-----BEGIN SEATIFY LICENSE FILE-----".
	LicenseFile string

	// IssuedAt is the time when Seatify issued the file. It is nil when Valid is false.
	IssuedAt *time.Time

	// ExpiresAt is the time when the file expires. It is nil when Valid is false. This is not the
	// expiry date of the license. Check out a new file before this time.
	ExpiresAt *time.Time

	// TTL is the lifetime of the file. It is zero when Valid is false.
	TTL time.Duration

	// SignedAt is the date that the License API signed the answer. You can store it as the latest
	// time that the application has read.
	SignedAt time.Time
}

// CheckOut returns a signed license file. The application can check the license from the file when the
// License API cannot be reached.
//
// Check out a new file after each successful validation. The policy of the license must allow offline
// validation. When the policy binds devices, the device must claim the license first, and the file is
// valid on this device only. Seatify signs the file with the key that SigningKeyID of the
// [LicenseClientConfig] names.
//
// Decide on Valid of the answer. A refused check-out is not an error.
func (c *LicenseClient) CheckOut(ctx context.Context, request CheckOutRequest) (LicenseCheckOut, error) {
	body, err := c.requestBody(request.LicenseKey, request.Device, c.systemDetails())
	if err != nil {
		return LicenseCheckOut{}, err
	}

	var answer struct {
		Valid       *bool         `json:"valid"`
		Reason      LicenseReason `json:"reason"`
		Certificate string        `json:"certificate"`
		Issued      *time.Time    `json:"issued"`
		ExpiresAt   *time.Time    `json:"expires_at"`
		TTL         int64         `json:"ttl"`
	}

	signedAt, err := c.send(ctx, http.MethodPost, "v1/licenses/check-out", body, &answer)
	if err != nil {
		return LicenseCheckOut{}, err
	}

	if answer.Valid == nil {
		return LicenseCheckOut{}, ErrUnreadableAnswer
	}
	if *answer.Valid && (answer.Certificate == "" || answer.Issued == nil || answer.ExpiresAt == nil || answer.TTL == 0) {
		return LicenseCheckOut{}, ErrUnreadableAnswer
	}

	return LicenseCheckOut{
		Valid:       *answer.Valid,
		Reason:      answer.Reason,
		LicenseFile: answer.Certificate,
		IssuedAt:    answer.Issued,
		ExpiresAt:   answer.ExpiresAt,
		TTL:         time.Duration(answer.TTL) * time.Second,
		SignedAt:    signedAt,
	}, nil
}
