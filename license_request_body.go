package seatify

import "strings"

type licenseRequestBody struct {
	Key     string       `json:"key,omitempty"`
	Device  deviceBody   `json:"device"`
	User    *LicenseUser `json:"user,omitempty"`
	App     *appBody     `json:"app,omitempty"`
	Process *processBody `json:"process,omitempty"`
}

type deviceBody struct {
	Fingerprint     string `json:"fingerprint"`
	Hostname        string `json:"hostname,omitempty"`
	Platform        string `json:"platform,omitempty"`
	PlatformVersion string `json:"platform_version,omitempty"`
	Arch            string `json:"arch,omitempty"`
	Model           string `json:"model,omitempty"`
}

type appBody struct {
	Version string `json:"version,omitempty"`
	Build   string `json:"build,omitempty"`
	Locale  string `json:"locale,omitempty"`
}

type processBody struct {
	PID string `json:"pid"`
}

func (c *LicenseClient) requestBody(licenseKey string, device *Device, details systemDetails) (licenseRequestBody, error) {
	if device == nil {
		current, err := c.deviceIdentity.Device()
		if err != nil {
			return licenseRequestBody{}, err
		}
		device = &current
	}

	body := licenseRequestBody{
		Key: strings.ToUpper(strings.TrimSpace(licenseKey)),
		Device: deviceBody{
			Fingerprint:     device.Fingerprint,
			Hostname:        device.Hostname,
			Platform:        details.platform,
			PlatformVersion: details.platformVersion,
			Arch:            details.arch,
			Model:           details.model,
		},
	}
	if app := (appBody{Version: details.appVersion, Build: details.appBuild, Locale: details.locale}); app != (appBody{}) {
		body.App = &app
	}

	return body, nil
}
