# Fresh private release acquisition, December 2, 2026

Two independent agent simulations used authorized access to acquire the same published release, v0.1.0-rc.25. Both ran on Debian 13.7, Linux x86-64, with preinstalled language runtimes. Each started in a different empty installation directory on the same managed host. The CLI run downloaded a new release ZIP. The Go run fetched the tagged module and its dependencies into empty module and build caches. Human usability, anonymous access and installation on other operating systems have not been measured.

| Run | Time observed | First point of confusion and recovery |
| --- | --- | --- |
| Python 3.12.14, released CLI, temporary SQLite | 39 s from starting the ZIP download to complete replay | The release list showed only prereleases. Selected the newest published tag explicitly and downloaded both the binary ZIP and its checksum manifest. |
| Go 1.26.5, tagged module, memory store | 238 s from discovery to complete replay, including 110 s for the successful acquisition, compile and replay | GitHub’s latest-release endpoint returned 404 for the prerelease. Selected the latest published non-draft tag. The managed Git credential route accepted the repository URL ending in `.git`. A process-scoped rewrite let Go fetch the private module. |

The Linux ZIP matched SHA-256 `4063a715758ac81e41bff02d6e0d49d1c7fdc3d8b9a70d72a7c4f52e806c18f8`. The executable reported `planfi 0.1.0-rc.25`. Go reported the module at Git commit `d9972d04ba090b4cc16187b9077d48116400541c` with sum `h1:QGhfWvsBNFUNTbYvmcIozNpcNQdU4NBkq/EIEquD6Sc=`. The independently resolved GitHub tag pointed to the same commit and `go mod verify` passed.

## Household results

Each invented household started with $25,000 invested, $5,000 in independent cash and zero growth, inflation and contributions. January’s Budget had $1,400 on January 1 and zero scheduled flows. Selecting January supplied its **projected January 31 closing cash** to the saved Invest forecast. Each app captured that forecast, saved its receipt, revised the Budget opening balance, and replayed the saved receipt without opening the household.

| Path | Independent net worth | Captured | Edited Budget cash | Live net worth | Replayed |
| --- | ---: | ---: | ---: | ---: | ---: |
| Released CLI | $30,000.00 | $26,400.00 | $1,760.42 | $26,760.42 | $26,400.00 |
| Tagged Go library | $30,000.00 | $26,400.00 | $1,523.15 | $26,523.15 | $26,400.00 |

These are USD balances. Month 0 is the opening Invest balance and month 12 closes the twelfth projected month. Both simulations produced identical complete captured and replayed row objects for every offset from 0 through 12. [All 13 observed replayed rows](replayed-rows.json)

## Repeat with the same release

Start with [installation and checksum verification](../../../docs/install.md) and the [unaided trial brief](../../../docs/developer-trial.md). To run the automated checks, keep these probe files in a separate local copy. The released ZIP and module supply the engine.

For the CLI, use Python’s standard library and the extracted binary. The script creates its own SQLite household and returns the four series and cash source as JSON.

```sh
python3 /path/to/acquisition/cli.py /path/to/release/planfi > cli-rows.json
```

For Go, start in an empty directory with authenticated Git, Go 1.26.5 and access to the private module. The new app uses a memory store. The SQLite-free build exercises that same public library entry point.

```sh
export GOWORK=off GOPRIVATE=github.com/KameronKales/planfi-cli
export GOMODCACHE="$PWD/modules" GOCACHE="$PWD/build-cache"
cp /path/to/acquisition/testdata/go_trial.go main.go
go mod init example.org/trial
go get github.com/KameronKales/planfi-cli/planning@v0.1.0-rc.25
go mod verify
go list -m -json github.com/KameronKales/planfi-cli@v0.1.0-rc.25
go run -tags planfi_nosqlite main.go > go-rows.json
```

The **Fresh private release acquisition** PR workflow repeats these checks on separate Ubuntu 24.04 hosted runners when the probes change. Its per-route artifacts include the acquisition identity, OS, elapsed time and complete replayed rows. Those machine runs are repeatability checks.
