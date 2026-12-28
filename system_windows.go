package seatify

import (
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const systemPlatform = "windows"

// The machine types are from winnt.h.
const (
	machineX86   = 0x014c
	machineARM   = 0x01c4
	machineAMD64 = 0x8664
	machineARM64 = 0xaa64
)

func readHardwareID() (string, error) {
	// The view of a 32-bit program on 64-bit Windows has no MachineGuid.
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Cryptography`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return "", fmt.Errorf("the registry key of the MachineGuid cannot be opened: %w", err)
	}
	defer key.Close()

	machineGUID, _, err := key.GetStringValue("MachineGuid")
	if err != nil {
		return "", fmt.Errorf("the MachineGuid cannot be read: %w", err)
	}

	return machineGUID, nil
}

func readHostname() string {
	hostname, _ := os.Hostname()

	return hostname
}

func readPlatformVersion() string {
	version := windows.RtlGetVersion()

	return fmt.Sprintf("%d.%d.%d", version.MajorVersion, version.MinorVersion, version.BuildNumber)
}

func readArchitecture() string {
	var processMachine, nativeMachine uint16
	if err := windows.IsWow64Process2(windows.CurrentProcess(), &processMachine, &nativeMachine); err != nil {
		return ""
	}

	switch nativeMachine {
	case machineAMD64:
		return "amd64"
	case machineARM64:
		return "arm64"
	case machineX86:
		return "x86"
	case machineARM:
		return "arm"
	default:
		return ""
	}
}

func readModel() string {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\BIOS`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()

	model, _, _ := key.GetStringValue("SystemProductName")

	return model
}

func readLocale() string {
	languages, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err != nil || len(languages) == 0 {
		return ""
	}

	return languages[0]
}

func readUptime() time.Duration {
	return windows.DurationSinceBoot()
}
