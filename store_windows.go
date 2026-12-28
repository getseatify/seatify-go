package seatify

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

const maxInUseWait = 500 * time.Millisecond

// The config directory of the user is a roaming folder, which can follow the user to another device.
// The stored license belongs to this device. The cache directory is the folder %LocalAppData%, which
// stays on the device.
func userStoreDir() (string, error) {
	return os.UserCacheDir()
}

// Windows refuses to replace or to open a file for the short time in which another program uses it, such
// as another copy of the application or a virus scanner.
func retryWhileInUse(operation func() error) error {
	deadline := time.Now().Add(maxInUseWait)
	for {
		err := operation()
		isInUse := errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED)
		if !isInUse || time.Now().After(deadline) {
			return err
		}
		time.Sleep(5 * time.Millisecond)
	}
}
