//go:build !android

package seatify

import (
	"os"
	"strings"
	"testing"
)

func TestHardwareIDIsTheContentOfTheMachineIDFile(t *testing.T) {
	content, err := os.ReadFile("/etc/machine-id")
	if err != nil {
		t.Skipf("This device has no machine ID: %v", err)
	}

	// The test does not print the ID, because the log of a test can be public.
	if hardwareID, err := readHardwareID(); err != nil || hardwareID != string(content) {
		t.Errorf("The hardware ID is another ID, and the error is %v.", err)
	}
}

func TestLinuxVersionStartsWithTheDistribution(t *testing.T) {
	osRelease, err := os.ReadFile("/etc/os-release")
	if err != nil {
		t.Skipf("This device has no release file: %v", err)
	}

	id, _, _ := strings.Cut(readPlatformVersion(), " ")
	if id == "" || !strings.Contains(string(osRelease), id) {
		t.Errorf("The version is %q.", readPlatformVersion())
	}
}
