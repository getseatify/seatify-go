package seatify

import (
	"slices"
	"testing"
)

func TestEachOptionSetsOnlyItsOwnDetails(t *testing.T) {
	if details := readSystemDetails(LicenseClientConfig{OmitPlatform: true}); details != (systemDetails{}) {
		t.Errorf("The details without a platform are %+v.", details)
	}

	application := readSystemDetails(LicenseClientConfig{OmitPlatform: true, AppVersion: "2.4.1", AppBuild: "812"})
	if application != (systemDetails{appVersion: "2.4.1", appBuild: "812"}) {
		t.Errorf("The details of the application are %+v.", application)
	}

	platform := readSystemDetails(LicenseClientConfig{})
	if platform.platform != systemPlatform || platform.model != "" || platform.locale != "" {
		t.Errorf("The default details are %+v.", platform)
	}

	optional := readSystemDetails(LicenseClientConfig{OmitPlatform: true, IncludeModel: true, IncludeLocale: true})
	if optional != (systemDetails{model: readModel(), locale: readLocale()}) {
		t.Errorf("The optional details are %+v.", optional)
	}
}

func TestSystemReportsItsVersionAndItsArchitecture(t *testing.T) {
	details := readSystemDetails(LicenseClientConfig{})

	if details.platformVersion == "" || !slices.Contains([]string{"amd64", "arm64", "x86", "arm"}, details.arch) {
		t.Errorf("The details are %+v.", details)
	}
}

func TestLinuxArchitecture(t *testing.T) {
	for machine, expected := range map[string]string{
		"x86_64":  "amd64",
		"aarch64": "arm64",
		"armv8l":  "arm64",
		"armv7l":  "arm",
		"armv6l":  "arm",
		"i686":    "x86",
		"riscv64": "",
	} {
		if arch := linuxArchitecture(machine); arch != expected {
			t.Errorf("The machine %s has the architecture %q.", machine, arch)
		}
	}
}

func TestLinuxVersion(t *testing.T) {
	for osRelease, expected := range map[string]string{
		"PRETTY_NAME=\"Ubuntu 24.04.1 LTS\"\nVERSION_ID=\"24.04\"\nVERSION_CODENAME=noble\nID=ubuntu\nID_LIKE=debian\n": "ubuntu 24.04",
		"NAME=\"Arch Linux\"\nID=arch\nBUILD_ID=rolling\n":                                                              "arch",
		"ID='opensuse-leap'\r\nVERSION_ID='15.6'\r\n":                                                                   "opensuse-leap 15.6",
		"VERSION_ID=1\n": "",
		"":               "",
	} {
		if version := linuxVersion(osRelease); version != expected {
			t.Errorf("The file %q gives the version %q.", osRelease, version)
		}
	}
}

func TestLinuxLocale(t *testing.T) {
	for _, test := range []struct {
		environment map[string]string
		expected    string
	}{
		{map[string]string{"LANG": "de_DE.UTF-8"}, "de-DE"},
		{map[string]string{"LANG": "de_DE.UTF-8", "LC_MESSAGES": "fr_FR.UTF-8"}, "fr-FR"},
		{map[string]string{"LANG": "de_DE.UTF-8", "LC_MESSAGES": "fr_FR.UTF-8", "LC_ALL": "es_ES@euro"}, "es-ES"},
		{map[string]string{"LANG": "C.UTF-8"}, ""},
		{map[string]string{"LANG": "POSIX"}, ""},
		{nil, ""},
	} {
		if locale := linuxLocale(func(name string) string { return test.environment[name] }); locale != test.expected {
			t.Errorf("The environment %v gives the locale %q.", test.environment, locale)
		}
	}
}

func TestDarwinLocale(t *testing.T) {
	for output, expected := range map[string]string{
		"(\n    \"de-DE\",\n    \"en-DE\"\n)\n": "de-DE",
		"(\n    en,\n    \"uk-UA\"\n)\n":        "en",
		"(\n)\n":                                "",
		"":                                      "",
	} {
		if locale := darwinLocale(output); locale != expected {
			t.Errorf("The output %q gives the locale %q.", output, locale)
		}
	}
}
