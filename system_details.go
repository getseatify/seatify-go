package seatify

import (
	"strings"
)

type systemDetails struct {
	platform        string
	platformVersion string
	arch            string
	model           string
	appVersion      string
	appBuild        string
	locale          string
}

func readSystemDetails(config LicenseClientConfig) systemDetails {
	details := systemDetails{appVersion: config.AppVersion, appBuild: config.AppBuild}
	if !config.OmitPlatform {
		details.platform = systemPlatform
		details.platformVersion = readPlatformVersion()
		details.arch = readArchitecture()
	}
	if config.IncludeModel {
		details.model = readModel()
	}
	if config.IncludeLocale {
		details.locale = readLocale()
	}

	return details
}

// The kernel reports the processor, also to a 32-bit program. A 32-bit program can see an ARM
// processor with 64 bits as armv8l.
func linuxArchitecture(machine string) string {
	switch machine {
	case "x86_64":
		return "amd64"
	case "aarch64", "armv8l":
		return "arm64"
	case "i386", "i486", "i586", "i686":
		return "x86"
	}
	if strings.HasPrefix(machine, "arm") {
		return "arm"
	}

	return ""
}

func linuxVersion(osRelease string) string {
	var id, versionID string
	for line := range strings.Lines(osRelease) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch name {
		case "ID":
			id = strings.Trim(value, `"'`)
		case "VERSION_ID":
			versionID = strings.Trim(value, `"'`)
		}
	}
	if id == "" {
		return ""
	}

	return strings.TrimSpace(id + " " + versionID)
}

// The variables are in the order in which a Linux program reads them. The language comes from the
// first variable that is set.
func linuxLocale(getenv func(string) string) string {
	for _, name := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		value := getenv(name)
		if value == "" {
			continue
		}

		value, _, _ = strings.Cut(value, ".")
		value, _, _ = strings.Cut(value, "@")
		if value == "C" || value == "POSIX" {
			return ""
		}

		return strings.ReplaceAll(value, "_", "-")
	}

	return ""
}

// The input is the output of "defaults read -g AppleLanguages", with one language in each line and
// the preferred language first.
func darwinLocale(appleLanguages string) string {
	for line := range strings.Lines(appleLanguages) {
		if language := strings.Trim(line, " \t\r\n(),\""); language != "" {
			return language
		}
	}

	return ""
}
