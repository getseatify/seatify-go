# Examples

Each folder has one small program. The constants at the top of each program hold placeholders. Replace them with the values of your product from the Seatify dashboard.

The programs expect a policy that encrypts license files. For a policy with plain license files, use `LicenseFilePlain`. For a policy without offline validation, leave `LicenseFileAlgorithm` empty.

| Example | It shows |
| --- | --- |
| [`license-manager`](license-manager/main.go) | A command-line tool that activates a license, starts a trial, shows the state and releases the license |
| [`service`](service/main.go) | A program that runs for a long time, follows each change of the state and stops cleanly |
| [`updates`](updates/main.go) | An update check, a download and the verification of the downloaded file |
| [`license-client`](license-client/main.go) | A license check without the license manager, with a license file for the time without a network |

Clone the repository, and run an example from its root folder:

```bash
go run ./examples/license-manager status
```
