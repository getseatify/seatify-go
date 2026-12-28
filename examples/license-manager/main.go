// This example is a command-line tool that keeps its license with the license manager.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"

	"github.com/getseatify/seatify-go"
)

const (
	productID      = "<product id>"
	publishableKey = "<publishable key>"
	signingKeyID   = "<key id>"
	publicKey      = "<public key in Base64>"
	appVersion     = "1.0.0"
)

const usage = "Use one of these commands: status, activate <license key>, trial, release."

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}

	manager, err := seatify.NewLicenseManager(seatify.LicenseManagerConfig{
		ProductID:            productID,
		PublishableKey:       publishableKey,
		SigningKeyID:         signingKeyID,
		SigningKeys:          map[string]string{signingKeyID: publicKey},
		LicenseFileAlgorithm: seatify.LicenseFileEncrypted,
		AppVersion:           appVersion,
	})
	if err != nil {
		return err
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	manager.Start(ctx)
	defer manager.Stop(context.Background())

	switch {
	case args[0] == "status":
	case args[0] == "activate" && len(args) == 2:
		err = manager.Activate(ctx, seatify.ActivateRequest{LicenseKey: args[1]})
	case args[0] == "trial":
		err = manager.StartTrial(ctx, seatify.ManagedTrialRequest{})
	case args[0] == "release":
		err = manager.Release(ctx)
	default:
		return errors.New(usage)
	}
	if err != nil {
		return explain(err)
	}

	showState(manager.State())

	return nil
}

func showState(state seatify.State) {
	switch state.Kind {
	case seatify.StateLicensed:
		fmt.Println("The license is active.")
	case seatify.StateTrial:
		fmt.Println("The trial ends on", state.License.ExpiresAt.Local().Format("January 2, 2006 at 15:04."))
	case seatify.StateTrialEnded:
		fmt.Println("The trial has ended.")
	case seatify.StateRefused:
		fmt.Println("The license cannot be used:", state.Reason)
	case seatify.StateUnverified:
		fmt.Println("Connect to the internet to check the license.")
	case seatify.StateStorageUnavailable:
		fmt.Println("The stored license cannot be read:", state.Err)
	default:
		fmt.Println("This device has no license.")
	}

	if state.GrantsAccess() {
		for _, entitlement := range state.License.Entitlements {
			fmt.Println("The license includes", entitlement.Name)
		}
	}
}

func explain(err error) error {
	var refused *seatify.LicenseRefusedError

	switch {
	case errors.As(err, &refused) && refused.Reason == seatify.ReasonLicenseNotFound:
		return errors.New("no license has this key")
	case errors.As(err, &refused) && refused.Reason == seatify.ReasonDeviceLimitReached:
		return errors.New("the license is already in use on the maximum number of devices")
	case errors.Is(err, seatify.ErrNetwork):
		return errors.New("Seatify cannot be reached, so check the internet connection")
	default:
		return err
	}
}
