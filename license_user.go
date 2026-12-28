package seatify

// LicenseUser is the person who uses a license. A claim needs the user when the policy binds users.
//
// Seatify writes the email address and the name only into empty properties of the user. A later claim
// never changes a value that is already set.
type LicenseUser struct {
	// ExternalRef is the user ID from your own system. Use the same value every time. The License
	// API compares the reference as an exact string, and it accepts up to 191 characters.
	ExternalRef string `json:"external_ref"`

	// Email is the email address of the person. It can be empty.
	Email string `json:"email,omitempty"`

	// FirstName is the first name of the person. It can be empty.
	FirstName string `json:"first_name,omitempty"`

	// LastName is the last name of the person. It can be empty.
	LastName string `json:"last_name,omitempty"`
}
