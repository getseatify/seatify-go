//go:build !ios

package seatify

import (
	"fmt"
	"os/exec"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const systemPlatform = "darwin"

// The kernel answers this call with IOPlatformUUID. The I/O Registry itself needs cgo, and a vendor
// could then not build for macOS on another platform.
func readHardwareID() (string, error) {
	var id [16]byte
	timeout := syscall.Timespec{Sec: 1}

	_, _, errno := syscall.Syscall(syscall.SYS_GETHOSTUUID, uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&timeout)), 0)
	if errno != 0 {
		return "", fmt.Errorf("the hardware UUID cannot be read: %w", errno)
	}
	if id == [16]byte{} {
		return "", nil
	}

	return fmt.Sprintf("%X-%X-%X-%X-%X", id[:4], id[4:6], id[6:8], id[8:10], id[10:]), nil
}

// The system function for the computer name needs cgo.
func readHostname() string {
	name, err := exec.Command("/usr/sbin/scutil", "--get", "ComputerName").Output()
	if err != nil {
		return ""
	}

	return string(name)
}

func readPlatformVersion() string {
	version, _ := unix.Sysctl("kern.osproductversion")

	return version
}

// An Intel build under Rosetta must send the architecture of the Mac. Otherwise, an Intel build and
// an Apple silicon build on one Mac would keep changing the stored value.
func readArchitecture() string {
	if isARM, err := unix.SysctlUint32("hw.optional.arm64"); err == nil && isARM == 1 {
		return "arm64"
	}

	return runtime.GOARCH
}

func readModel() string {
	model, _ := unix.Sysctl("hw.model")

	return model
}

// The system function for the preferred languages needs cgo.
func readLocale() string {
	languages, err := exec.Command("/usr/bin/defaults", "read", "-g", "AppleLanguages").Output()
	if err != nil {
		return ""
	}

	return darwinLocale(string(languages))
}

// On macOS, this clock also counts while the Mac sleeps. The clock of the Go runtime does not.
func readUptime() time.Duration {
	var uptime unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &uptime); err != nil {
		return time.Since(processStart)
	}

	return time.Duration(uptime.Nano())
}
