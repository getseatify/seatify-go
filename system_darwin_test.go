//go:build !ios

package seatify

import (
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

func run(t *testing.T, name string, arguments ...string) string {
	t.Helper()

	output, err := exec.Command(name, arguments...).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(output))
}

func TestHardwareIDIsThePlatformUUIDOfTheIORegistry(t *testing.T) {
	registry := run(t, "/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice")
	match := regexp.MustCompile(`"IOPlatformUUID" = "([^"]+)"`).FindStringSubmatch(registry)
	if match == nil {
		t.Fatal("The I/O Registry has no IOPlatformUUID.")
	}

	// The test does not print the ID, because the log of a test can be public.
	if hardwareID, err := readHardwareID(); err != nil || hardwareID != match[1] {
		t.Errorf("The hardware ID is another ID, and the error is %v.", err)
	}
}

func TestMacReportsItsOwnValues(t *testing.T) {
	details := readSystemDetails(LicenseClientConfig{IncludeModel: true})

	arch := "amd64"
	if run(t, "/usr/sbin/sysctl", "-in", "hw.optional.arm64") == "1" {
		arch = "arm64"
	}
	expected := systemDetails{
		platform:        "darwin",
		platformVersion: run(t, "/usr/bin/sw_vers", "-productVersion"),
		arch:            arch,
		model:           run(t, "/usr/sbin/sysctl", "-n", "hw.model"),
	}
	if details != expected {
		t.Errorf("The details are %+v.", details)
	}
}
