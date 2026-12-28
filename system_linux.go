//go:build !android

package seatify

import (
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const systemPlatform = "linux"

func readHardwareID() (string, error) {
	machineID, err := os.ReadFile("/etc/machine-id")

	return string(machineID), err
}

func readHostname() string {
	hostname, _ := os.Hostname()

	return hostname
}

func readPlatformVersion() string {
	osRelease, err := os.ReadFile("/etc/os-release")
	if err != nil {
		osRelease, _ = os.ReadFile("/usr/lib/os-release")
	}

	return linuxVersion(string(osRelease))
}

func readArchitecture() string {
	var name unix.Utsname
	if err := unix.Uname(&name); err != nil {
		return ""
	}

	return linuxArchitecture(unix.ByteSliceToString(name.Machine[:]))
}

func readModel() string {
	model, err := os.ReadFile("/sys/class/dmi/id/product_name")
	if err != nil {
		// An ARM board, such as a Raspberry Pi, has a device tree and no DMI table. The text in the
		// device tree ends with a null byte.
		model, _ = os.ReadFile("/proc/device-tree/model")
	}

	return strings.Trim(string(model), "\x00\n ")
}

func readLocale() string {
	return linuxLocale(os.Getenv)
}

// On Linux, only this clock also counts while the device sleeps.
func readUptime() time.Duration {
	var uptime unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &uptime); err != nil {
		return time.Since(processStart)
	}

	return time.Duration(uptime.Nano())
}
