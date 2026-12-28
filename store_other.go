//go:build !windows

package seatify

import "os"

func userStoreDir() (string, error) {
	return os.UserConfigDir()
}

func retryWhileInUse(operation func() error) error {
	return operation()
}
