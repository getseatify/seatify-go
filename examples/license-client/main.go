// This example checks a license with the license client. The program stores the license file itself, and
// it uses the file when Seatify cannot be reached.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/getseatify/seatify-go"
)

const (
	publishableKey = "<publishable key>"
	signingKeyID   = "<key id>"
	publicKey      = "<public key in Base64>"
	appVersion     = "1.0.0"
)

var signingKeys = map[string]string{signingKeyID: publicKey}

type storedLicense struct {
	LicenseFile  string    `json:"license_file"`
	LatestSeenAt time.Time `json:"latest_seen_at"`
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "Pass the license key.")
		os.Exit(2)
	}
	if err := run(context.Background(), os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, licenseKey string) error {
	client, err := seatify.NewLicenseClient(seatify.LicenseClientConfig{
		PublishableKey: publishableKey,
		SigningKeyID:   signingKeyID,
		SigningKeys:    signingKeys,
		AppVersion:     appVersion,
	})
	if err != nil {
		return err
	}

	// A device that already has a device slot uses the same slot again.
	check, err := client.Claim(ctx, seatify.ClaimRequest{LicenseKey: licenseKey})
	if errors.Is(err, seatify.ErrNetwork) || errors.Is(err, seatify.ErrInvalidSignature) {
		return checkOffline(licenseKey)
	}
	if err != nil {
		return err
	}
	if !check.Valid {
		// A stored file would still grant access without a network.
		return errors.Join(fmt.Errorf("the license cannot be used: %s", check.Reason), remove())
	}
	fmt.Println("Seatify confirmed the license.")

	checkOut, err := client.CheckOut(ctx, seatify.CheckOutRequest{LicenseKey: licenseKey})
	if err != nil {
		return err
	}
	if !checkOut.Valid {
		return fmt.Errorf("the license has no license file: %s", checkOut.Reason)
	}

	return save(storedLicense{LicenseFile: checkOut.LicenseFile, LatestSeenAt: checkOut.SignedAt})
}

func checkOffline(licenseKey string) error {
	stored, err := load()
	if err != nil {
		return fmt.Errorf("Seatify cannot be reached, and no license file is stored: %w", err)
	}

	contents, err := seatify.OpenLicenseFile(seatify.OpenLicenseFileRequest{
		LicenseFile: stored.LicenseFile,
		LicenseKey:  licenseKey,
		SigningKeys: signingKeys,
		Algorithm:   seatify.LicenseFileEncrypted,
	})
	if err != nil {
		return err
	}

	check, err := contents.Check(seatify.LicenseFileCheckRequest{LatestSeenAt: stored.LatestSeenAt})
	if err != nil {
		return err
	}
	if !check.Valid {
		return fmt.Errorf("the license cannot be used: %s", check.Reason)
	}
	fmt.Println("The license file confirmed the license.")

	// The next check refuses the file when the clock of the device was set back.
	stored.LatestSeenAt = check.LatestSeenAt

	return save(stored)
}

func storePath() (string, error) {
	dir, err := os.UserConfigDir()

	return filepath.Join(dir, "seatify-example", "license.json"), err
}

func load() (storedLicense, error) {
	var stored storedLicense
	path, err := storePath()
	if err != nil {
		return stored, err
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return stored, err
	}

	err = json.Unmarshal(content, &stored)

	return stored, err
}

func remove() error {
	path, err := storePath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); !errors.Is(err, os.ErrNotExist) {
		return err
	}

	return nil
}

func save(stored storedLicense) error {
	path, err := storePath()
	if err != nil {
		return err
	}
	content, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}

	return os.WriteFile(path, content, 0o600)
}
