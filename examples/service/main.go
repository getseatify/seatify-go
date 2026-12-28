// This example is a service that follows the state of its license until the system stops it.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/getseatify/seatify-go"
)

const (
	productID      = "<product id>"
	publishableKey = "<publishable key>"
	signingKeyID   = "<key id>"
	publicKey      = "<public key in Base64>"
	appVersion     = "1.0.0"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	manager, err := seatify.NewLicenseManager(seatify.LicenseManagerConfig{
		ProductID:            productID,
		PublishableKey:       publishableKey,
		SigningKeyID:         signingKeyID,
		SigningKeys:          map[string]string{signingKeyID: publicKey},
		LicenseFileAlgorithm: seatify.LicenseFileEncrypted,
		AppVersion:           appVersion,
		// A system service often has no user folder. systemd sets this variable when the unit has the
		// setting StateDirectory. An empty value means the folder of the user.
		StoreDir: os.Getenv("STATE_DIRECTORY"),
	})
	if err != nil {
		return err
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	manager.Start(ctx)
	// The signal ends ctx, and Stop needs a context that has not ended.
	defer manager.Stop(context.Background())

	if key := os.Getenv("LICENSE_KEY"); key != "" && manager.StoredLicenseKey() == "" {
		if err := manager.Activate(ctx, seatify.ActivateRequest{LicenseKey: key}); err != nil {
			return err
		}
	}

	for state := range manager.Updates(ctx) {
		if state.GrantsAccess() {
			log.Print("The service works, because the license is active.")
		} else {
			log.Printf("The service waits for a license. The state is %s. %s", state.Kind, state.Reason)
		}
	}

	return nil
}
