// Package seatify adds Seatify licensing to a Go application.
//
// Most applications use only [LicenseManager]. It stores the license, validates it and works without a
// network.
//
// [LicenseClient] sends requests to the License API. It verifies the signature of every answer
// against the signing keys that the application embeds. A refused license is a result and not an error,
// so decide on Valid of a [LicenseCheck].
//
// [OpenLicenseFile] opens a signed license file, so an application can check the license when the
// License API cannot be reached. [LicenseClient.CheckOut] returns the file.
//
// [DistributionClient] checks for an update of the application and verifies the downloaded file.
package seatify
