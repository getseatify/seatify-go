//go:build (!darwin && !linux && !windows) || ios || android

package seatify

import (
	"fmt"
	"os"
	"runtime"
	"time"
)

const systemPlatform = runtime.GOOS

func readHardwareID() (string, error) {
	return "", fmt.Errorf("the SDK cannot read a hardware ID on %s", runtime.GOOS)
}

func readHostname() string {
	hostname, _ := os.Hostname()

	return hostname
}

func readPlatformVersion() string {
	return ""
}

func readArchitecture() string {
	if runtime.GOARCH == "386" {
		return "x86"
	}

	return runtime.GOARCH
}

func readModel() string {
	return ""
}

func readLocale() string {
	return ""
}

func readUptime() time.Duration {
	return time.Since(processStart)
}
