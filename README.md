# Seatify for Go

[![Go Reference](https://pkg.go.dev/badge/github.com/getseatify/seatify-go.svg)](https://pkg.go.dev/github.com/getseatify/seatify-go)

The Seatify Go SDK keeps the [Seatify](https://seatify.dev) license of a Go application valid. It also starts trials and checks for updates. Every answer from Seatify is verified against the signing keys that the application embeds.

## Requirements

- Go 1.26 or later
- macOS, Windows or Linux. On another platform, the application sets its own [device](#the-device).

The only dependency is `golang.org/x/sys`. The SDK does not need cgo.

## Installation

```bash
go get github.com/getseatify/seatify-go
```

## Examples

The folder [`examples`](examples) has small programs that you can run: a command-line tool with a license, a service, an update check and a license check without the license manager.

## Usage

Copy the product ID and the publishable key of your product from the Seatify dashboard. Also copy the key ID and the public key of your signing key. Embed these values in your application.

### The license manager

Most applications use only `LicenseManager`. It stores the license, validates it and works without a network:

```go
manager, err := seatify.NewLicenseManager(seatify.LicenseManagerConfig{
	ProductID:            "<product id>",
	PublishableKey:       "<publishable key>",
	SigningKeyID:         "<key id>",
	SigningKeys:          map[string]string{"<key id>": "<public key in Base64>"},
	LicenseFileAlgorithm: seatify.LicenseFileEncrypted,
	AppVersion:           version,
})
if err != nil {
	return err
}

manager.Start(ctx)
defer manager.Stop(context.Background())

if state := manager.State(); state.GrantsAccess() {
	unlockFeatures(state.License.Entitlements)
}
```

`LicenseFileAlgorithm` must be the algorithm of your policy. Leave it empty when the policy does not allow offline validation.

With a valid license file, `Start` does not wait for the network, and the manager validates the license in the background. `Stop` gives this validation up to two seconds to finish. It also frees the device slot or the process slot of this run. Pass a context to `Stop` that has not ended.

Go does not tell a package when the program ends. Catch the signals of the system, so that `Stop` also runs after Ctrl+C or when a service is stopped:

```go
ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
defer cancel()

manager.Start(ctx)
defer manager.Stop(context.Background())

return run(ctx)
```

`os.Exit` and `log.Fatal` skip deferred calls. Call `Stop` before them.

Activate the license key that the user enters:

```go
err := manager.Activate(ctx, seatify.ActivateRequest{LicenseKey: licenseKey})

var refused *seatify.LicenseRefusedError
if errors.As(err, &refused) {
	return fmt.Errorf("the license was refused: %s", refused.Reason)
}
```

| Method | Purpose |
| --- | --- |
| `Activate` | Claims the license and stores it. |
| `StartTrial` | Starts the trial of the product and stores it. |
| `Refresh` | Validates the stored license. |
| `Release` | Frees the device slot and removes the stored license. |
| `Forget` | Removes the stored license without a request. |
| `ImportLicense` | Takes over a license that your application stored before it used the manager. |

Use the kind of the state to choose the message for the user:

```go
switch state := manager.State(); state.Kind {
case seatify.StateLicensed, seatify.StateTrial:
	showApplication()
case seatify.StateTrialEnded:
	showMessage("The trial has ended.")
case seatify.StateRefused:
	showMessage("The license cannot be used: " + string(state.Reason))
case seatify.StateUnverified:
	showMessage("Connect to the internet to check the license.")
default:
	askForLicenseKey()
}
```

`Updates` returns a channel with the current state and each new state. Read it in a program that runs for a long time, because the state can change at any time.

### Work in the background

From `Start` until `Stop`, the manager does this work without a call:

| Work | Time |
| --- | --- |
| It validates the license. | After each start and then every seven days, at the expiry date of the license, and at the end of its grace period |
| It renews the license file. | When a quarter of the lifetime of the file is left |
| It sends the heartbeats of the policy. | Shortly before each interval ends |
| It tries a failed validation again. | After one hour |
| It tries a failed heartbeat again. | After a quarter of the interval |

Set `RefreshInterval` and `RetryInterval` to change the seven days and the hour. Seatify can also ask the manager to wait longer.

When `StartTrial` cannot reach Seatify, it returns the error, and the manager tries the start again after `RetryInterval`. `TrialStartPending` is then `true`.

`LastError` returns the error of the latest validation. While the license file is valid, a failed validation does not change the state.

The manager stores the license in a file that only the user can read. The file is in the folder `seatify` in one of these places:

| Platform | Place |
| --- | --- |
| macOS | `~/Library/Application Support` |
| Windows | `%LocalAppData%` |
| Linux | `$XDG_CONFIG_HOME`, or `~/.config` |

A system service often has no user folder. Set `StoreDir` for it, such as `/var/lib/myapp`. To keep the license in another place, such as a keychain, set your own `Store`.

Several copies of your application can share the stored license. A copy never brings back a license that another copy released or replaced.

### Requests

`LicenseClient` sends one request for each endpoint of the License API and stores no data. Use it when the license manager does not fit your application:

```go
client, err := seatify.NewLicenseClient(seatify.LicenseClientConfig{
	PublishableKey: "<publishable key>",
	SigningKeyID:   "<key id>",
	SigningKeys:    map[string]string{"<key id>": "<public key in Base64>"},
})
if err != nil {
	return err
}

check, err := client.Claim(ctx, seatify.ClaimRequest{LicenseKey: licenseKey})
if err != nil {
	return err
}
if !check.Valid {
	return fmt.Errorf("the license was refused: %s", check.Reason)
}
```

A refused license is a result and not an error. Decide on `Valid`, and use `Reason` to choose the message for the user.

| Method | Purpose |
| --- | --- |
| `Ping` | Checks the publishable key and the connection. |
| `Claim` | Claims the license for the device and the user. |
| `Validate` | Checks the license. Call it on each start. |
| `Heartbeat` | Starts the heartbeat lease of the device again. |
| `Release` | Frees the device slot. |
| `CheckOut` | Returns a signed license file for a check without a network. |
| `StartTrial` | Starts the trial of the product, or returns the trial of the device. |
| `SpawnProcess`, `ProcessHeartbeat`, `ExitProcess` | Count the copies of the application that run on the device. |

### Users

If the policy binds users, pass the user in the claim:

```go
check, err := client.Claim(ctx, seatify.ClaimRequest{
	LicenseKey: licenseKey,
	User:       &seatify.LicenseUser{ExternalRef: "user-42", Email: "ada@example.com"},
})
```

### The device

The client identifies the device by a hash of its hardware ID. The hardware ID never leaves the device. All Seatify SDKs send the same fingerprint on one device.

The hardware ID exists on macOS, Windows and Linux. A container often has no hardware ID, and the methods then return `ErrFingerprintUnavailable`. Set your own fingerprint in this case:

```go
config.DeviceIdentity = seatify.Device{Fingerprint: "<your own value>"}
```

The SDK does not send the name of the device, because the name often contains the name of a person. To send it, set `DeviceIdentity` to `seatify.SystemDeviceIdentity{IncludeHostname: true}`.

### Device details

The dashboard shows where your application runs. Set these fields of `LicenseClientConfig` to choose the details:

| Field | Effect |
| --- | --- |
| `AppVersion`, `AppBuild` | Sends the version and the build of your application. |
| `OmitPlatform` | Does not send the platform, the version of the operating system and the architecture. |
| `IncludeModel` | Sends the model of the device. |
| `IncludeLocale` | Sends the preferred language of the user. |

### Work without a network

If the policy allows offline validation, check out a license file after each successful validation. Store the file next to the license key:

```go
checkOut, err := client.CheckOut(ctx, seatify.CheckOutRequest{LicenseKey: licenseKey})
if err != nil {
	return err
}
if checkOut.Valid {
	store(checkOut.LicenseFile, checkOut.SignedAt)
}
```

When Seatify cannot be reached, open the stored file and check it:

```go
contents, err := seatify.OpenLicenseFile(seatify.OpenLicenseFileRequest{
	LicenseFile: storedLicenseFile,
	LicenseKey:  licenseKey,
	SigningKeys: map[string]string{"<key id>": "<public key in Base64>"},
	Algorithm:   seatify.LicenseFileEncrypted,
})
if err != nil {
	return err
}

check, err := contents.Check(seatify.LicenseFileCheckRequest{LatestSeenAt: storedLatestSeenAt})
if err != nil {
	return err
}
if check.Valid {
	unlockFeatures(contents.Entitlements)
}
```

`Algorithm` must be the algorithm of your policy. Use `LicenseFilePlain` when the policy does not encrypt license files.

Store `check.LatestSeenAt` after each check, and pass it to the next check. The file is then refused when the clock of the device is set back. If you set `DeviceIdentity` in the client, set the same value in `OpenLicenseFileRequest`.

`Check` returns `ErrLicenseFileExpired` when the lifetime of the file has ended. Ask the user to connect to the internet, and check out a new file.

### Updates

`DistributionClient` checks for an update of your application. It uses the same signing keys as `LicenseClient`:

```go
distribution, err := seatify.NewDistributionClient(seatify.DistributionClientConfig{
	ProductID:    "<product id>",
	SigningKeyID: "<key id>",
	SigningKeys:  map[string]string{"<key id>": "<public key in Base64>"},
})
if err != nil {
	return err
}
```

A command-line tool can check for an update when it starts and tell the user about the new version. Set a short time limit, and ignore an error, so the tool also works without a network:

```go
ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
defer cancel()

check, err := distribution.CheckForUpdate(ctx, seatify.UpdateRequest{
	Version:    version,
	LicenseKey: licenseKey,
})
if err == nil && check.Update != nil {
	fmt.Fprintf(os.Stderr, "Version %s is available. You use version %s.\n", check.Update.Version, version)
}
```

`Version` must be a semantic version without the prefix `v`, such as `1.4.0`. The SDK sends the platform and the architecture of the running build. Leave `LicenseKey` empty when the distribution setting of your product is `open`.

These fields of `UpdateRequest` change the check:

| Field | Effect |
| --- | --- |
| `Channel` | Uses another channel than the channel of `Version`, such as `ChannelBeta`. |
| `Constraint` | Offers only versions on one line, such as `2` or `2.1`. |
| `Platform`, `Arch` | Choose the file for another platform or architecture. |
| `AnyPlatform` | Matches files of every platform. Use it for a file that has no platform. |
| `Filetype` | Chooses the file type when a release has several files for one platform. |
| `Device` | Shows the device in the activity of the license. Pass the device that your application claims the license with. |

If your application downloads the update itself, take the file from `check.Update.Artifact`. The field is `nil` when no single file matches the check. Send the license key with the download:

```go
req, err := http.NewRequestWithContext(ctx, http.MethodGet, artifact.URL, nil)
if err != nil {
	return err
}
req.Header.Set("Seatify-License-Key", licenseKey)
```

Verify the downloaded file before you install it:

```go
if err := distribution.Verify(*artifact, path); err != nil {
	return errors.Join(err, os.Remove(path))
}
```

`Verify` returns `ErrInvalidArtifact` when the file is not the file of the release. The SDK does not install the update, and it does not replace the running program.

### Errors

Test for an error with `errors.Is`. For example, `ErrInvalidSignature` means that the answer has no valid signature. Handle such an answer as if the API could not be reached.

Some errors have more data. Read the data with `errors.As`:

```go
var limited *seatify.RateLimitedError
if errors.As(err, &limited) {
	time.Sleep(limited.RetryAfter)
}
```

## Documentation

- The [reference](https://pkg.go.dev/github.com/getseatify/seatify-go) on pkg.go.dev describes every type and method.
- The [Seatify documentation](https://seatify.dev/docs/) has the guides and the API reference.

## License

The Seatify Go SDK is available under the MIT license. See [LICENSE](LICENSE).
