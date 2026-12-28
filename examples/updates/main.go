// This example checks for an update, downloads the file and verifies it.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"

	"github.com/getseatify/seatify-go"
)

const (
	productID    = "<product id>"
	signingKeyID = "<key id>"
	publicKey    = "<public key in Base64>"
	appVersion   = "1.0.0"
)

func main() {
	// An open product needs no license key.
	if err := run(os.Getenv("LICENSE_KEY")); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(licenseKey string) error {
	distribution, err := seatify.NewDistributionClient(seatify.DistributionClientConfig{
		ProductID:    productID,
		SigningKeyID: signingKeyID,
		SigningKeys:  map[string]string{signingKeyID: publicKey},
	})
	if err != nil {
		return err
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	check, err := distribution.CheckForUpdate(ctx, seatify.UpdateRequest{
		Version:    appVersion,
		LicenseKey: licenseKey,
	})
	if err != nil {
		return err
	}
	if !check.Valid {
		return fmt.Errorf("the license cannot be used: %s", check.Reason)
	}
	if check.Update == nil {
		fmt.Println("This is the newest version.")

		return nil
	}

	fmt.Printf("Version %s is available.\n", check.Update.Version)
	if check.Update.Artifact == nil {
		return errors.New("the release has no single file for this device")
	}

	path, err := download(ctx, *check.Update.Artifact, licenseKey)
	if err != nil {
		return err
	}
	if err := distribution.Verify(*check.Update.Artifact, path); err != nil {
		return errors.Join(err, os.Remove(path))
	}

	fmt.Println("The file is verified and can be installed:", path)

	return nil
}

func download(ctx context.Context, artifact seatify.Artifact, licenseKey string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, artifact.URL, nil)
	if err != nil {
		return "", err
	}
	if licenseKey != "" {
		req.Header.Set("Seatify-License-Key", licenseKey)
	}

	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the download answered with the status %s", res.Status)
	}

	dir, err := os.MkdirTemp("", "update-")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, filepath.Base(artifact.Filename))
	file, err := os.Create(path)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(file, res.Body)

	return path, errors.Join(err, file.Close())
}
