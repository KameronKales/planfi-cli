# Install PlanFi

Download the release ZIP for your platform, install via Homebrew, or build directly with Go. The ZIP contains the executable, examples and guides—installing from a ZIP requires no Go, Homebrew or GitHub CLI.

> **Pre-v1 / private checkout?** See [Getting Started (Pre-v1 Preview vs. v1)](early-access.md) to build the latest `main` commit and wire up TypeScript, Go, or AI agent onboarding.

## Download the right ZIP

Open [PlanFi Releases](https://github.com/KameronKales/planfi-cli/releases), expand **Assets**, and select the ZIP whose name ends with the suffix below.

| Computer | ZIP suffix | First command after extracting |
| --- | --- | --- |
| Mac with Apple Silicon | `darwin-arm64.zip` | `./planfi demo` |
| Intel Mac | `darwin-amd64.zip` | `./planfi demo` |
| Linux on Intel or AMD | `linux-amd64.zip` | `./planfi demo` |
| Linux on ARM64 | `linux-arm64.zip` | `./planfi demo` |
| Windows on Intel or AMD | `windows-amd64.zip` | `.\planfi.exe demo` |
| Windows on ARM64 | `windows-arm64.zip` | `.\planfi.exe demo` |

On macOS or Linux, `uname -m` in a native terminal usually reports `arm64`, `aarch64` or `x86_64`. On Windows, check **Settings → System → About → System type**. Open a terminal in the extracted directory before running the first command. The `source.zip` archive is for building the program yourself.

To use `planfi` from any folder, place the executable in a directory on your PATH. With a working install, `planfi guide start` opens the first-session guide offline. To upgrade a ZIP install, replace the executable with the one for your platform from the new release. The default household database lives in your user configuration directory. [Verify a download](releases.md) · [Back up your household](storage.md)

The preview downloads have no Apple notarization or Windows Authenticode publisher signature. Gatekeeper or SmartScreen can prompt or block first launch. Go installation from the tagged source is available below.

### Pin and verify a preview ZIP on Linux

The preview publishes release candidates. With an authorized GitHub CLI session, run `gh release list --repo KameronKales/planfi-cli` to see their tags. For the Linux x86-64 build used in the acquisition trial, run these commands in an empty directory:

```sh
gh release download v0.1.0-rc.25 --repo KameronKales/planfi-cli \
  --pattern planfi-0.1.0-rc.25-linux-amd64.zip --pattern SHA256SUMS
awk '$2 == "planfi-0.1.0-rc.25-linux-amd64.zip" {print}' SHA256SUMS | sha256sum -c -
unzip planfi-0.1.0-rc.25-linux-amd64.zip -d release
./release/planfi version
```

Expect the archive name followed by `OK` and the executable version `planfi 0.1.0-rc.25`. Run the first forecast with `./release/planfi ops example | ./release/planfi --json ops forecast`. The [integration guide](integration.md#capture-and-replay-a-receipt) covers a linked household and receipt replay.

## Homebrew on macOS or Linux

```sh
brew install KameronKales/tap/planfi
planfi demo
```

If Homebrew asks for tap trust, run `brew trust --formula kameronkales/tap/planfi` and repeat the install. This grants trust to the PlanFi formula.

Homebrew selects the binary for Apple Silicon, Intel Mac, Linux ARM64 or Linux x86-64 and checks its SHA-256 digest. Update with `brew update && brew upgrade planfi`. The tap tracks the latest PlanFi release, including release candidates. Homebrew installs the standalone executable and puts the sample files under `$(brew --prefix planfi)/share/planfi/examples`.

## Direct Go installation

Building PlanFi or importing the Go library requires Go 1.26.5 or later. Check your toolchain with `go version`, then install from any directory. [Module requirements](../go.mod)

```sh
go install github.com/KameronKales/planfi-cli/cmd/planfi@latest
planfi version
```

Use a release tag in place of `latest` to pin a build. Go writes the binary to the directory reported by `go env GOBIN`, or to the first GOPATH entry’s `bin` directory when GOBIN is empty. Add that directory to your PATH. Running the command again installs the selected version.
