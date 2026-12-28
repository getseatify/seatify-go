package seatify

import (
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

func TestHardwareIDIsTheMachineGUIDOfTheRegistry(t *testing.T) {
	output, err := exec.Command("reg", "query", `HKLM\SOFTWARE\Microsoft\Cryptography`, "/v", "MachineGuid", "/reg:64").Output()
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(output))

	// The test does not print the ID, because the log of a test can be public.
	if hardwareID, err := readHardwareID(); err != nil || hardwareID != fields[len(fields)-1] {
		t.Errorf("The hardware ID is another ID, and the error is %v.", err)
	}
}

func TestWindowsVersionHasThreeNumbers(t *testing.T) {
	output, err := exec.Command("cmd", "/c", "ver").Output()
	if err != nil {
		t.Fatal(err)
	}

	version := readPlatformVersion()
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(version) || !strings.Contains(string(output), version) {
		t.Errorf("The version is %q, and Windows shows %q.", version, output)
	}
}
