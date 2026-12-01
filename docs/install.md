# Install PlanFi

## Homebrew on macOS or Linux

```sh
brew install KameronKales/tap/planfi
planfi demo
```

If Homebrew asks for tap trust, run `brew trust --formula kameronkales/tap/planfi` and repeat the install. This grants trust to the PlanFi formula.

Homebrew selects the binary for Apple Silicon, Intel Mac, Linux ARM64 or Linux x86-64 and checks its SHA-256 digest. Update with `brew update && brew upgrade planfi`. The tap tracks the latest PlanFi release, including release candidates. Homebrew installs the standalone executable and puts the sample files under `$(brew --prefix planfi)/share/planfi/examples`.

## Direct Go installation

With the Go toolchain specified in [go.mod](../go.mod) or later, install from any directory.

```sh
go install github.com/KameronKales/planfi-cli/cmd/planfi@latest
planfi version
```

Use a release tag in place of `latest` to pin a build. Go writes the binary to the directory reported by `go env GOBIN`, or to the first GOPATH entry’s `bin` directory when GOBIN is empty. Add that directory to your PATH. Running the command again installs the selected version.

## Standalone downloads including Windows

Download your platform ZIP from [GitHub Releases](https://github.com/KameronKales/planfi-cli/releases). Choose `darwin`, `linux` or `windows`, and choose `arm64` for ARM or `amd64` for Intel/AMD 64-bit processors. Extract it and run `./planfi demo` from that directory, or `.\planfi.exe demo` in PowerShell. Put the executable in a directory on your PATH to use `planfi` anywhere. The release includes its SHA256SUMS file alongside the ZIPs. See the [verification guide](releases.md).

## While the repositories are private

These commands require access to the private repositories. For Go, authenticate Git and bypass the public module proxy and checksum service for this module only.

```sh
gh auth login
gh auth setup-git
GOPRIVATE=github.com/KameronKales/planfi-cli go install github.com/KameronKales/planfi-cli/cmd/planfi@latest
```

For Homebrew, authenticate Git as above. On Homebrew versions that require tap trust, run `brew trust --formula kameronkales/tap/planfi` before looking up the cache path. Then cache the release asset through GitHub CLI. Homebrew verifies that asset against the formula when installing. The regular Homebrew install command at the top works by itself once both repositories are public.

```sh
brew tap KameronKales/tap
formula=KameronKales/tap/planfi
archive=$(brew --cache --build-from-source "$formula")
asset=${archive##*--}
tag=v${asset#planfi-}
tag=${tag%-*-*.zip}
mkdir -p "$(dirname "$archive")"
test -f "$archive" || gh release download "$tag" --repo KameronKales/planfi-cli --pattern "$asset" --output "$archive"
brew install "$formula"
```
