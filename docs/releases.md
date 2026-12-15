# Build and verify a release

The source ZIP includes the complete CLI, its dependency checksums, tests, release scripts, and the list of files included in distribution. Extract the source archive and enter the `planfi` directory.

## Release on GitHub

Merge a change with its changeset into `main`. The Changesets workflow opens or updates a release pull request with the next version, changelog, package lock and embedded CLI version. Verify the current release PR head with the procedure below and complete the independent review. Merging the approved release PR starts the Release CLI workflow. It builds the archives once and runs the packaged first-launch test on native Linux, Windows and macOS GitHub runners. After all three pass it publishes the same six binary ZIPs, the manifest-selected source ZIP and `SHA256SUMS` on the repository’s Releases page. Node.js is used for release maintenance. The CLI runs as a standalone Go executable.

After publication, the Homebrew job reads SHA256SUMS from that GitHub Release and updates the four macOS and Linux downloads in `KameronKales/homebrew-tap`. Its write deploy key is scoped to that tap. The repository secret is `HOMEBREW_TAP_DEPLOY_KEY`. A retry of the Homebrew job reads the published checksums again. Direct Go installs use the same Git tag and repository module path.

The initial release channel is `rc`. Changesets increments the release candidate and GitHub marks it as a prerelease. To move to stable, run `npm exec -- changeset pre exit` and merge the changed prerelease state. Review the stable version pull request it generates. Retry a failed release from its original Actions run to use the same commit.

## Verify a Changesets release candidate

Run these commands from a reviewed checkout with GitHub CLI read access. Dispatch requires a maintainer with Actions write access. First ship the dispatch definition on `main` and let Changesets refresh its open `changeset-release/main` PR to include that definition. Keep the candidate on hold until the procedure has passed a hosted rehearsal in an authorized test repository. Record the rehearsal PR, run attempt and artifact links in the implementation review.

Production verification compares each Changesets release candidate against the previous published release and records the head SHAs, run attempts and verifier results on the release PR. [Implementation evidence](https://github.com/KameronKales/planfi-cli/pull/404)

Changesets uses the repository’s `GITHUB_TOKEN`. When it opens or updates a PR, GitHub can create a contributor run that requires approval and has zero jobs. Approve the ordinary PR workflow from the PR banner when required. Its checkout uses GitHub’s PR merge revision. A branch dispatch records the branch commit and checks it against the PR head captured by the maintainer. [GitHub trigger rules](https://docs.github.com/en/actions/how-tos/write-workflows/choose-when-workflows-run/trigger-a-workflow) · [Event refs and SHAs](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#workflow_dispatch) · [RC 29 approval-required run](https://github.com/KameronKales/planfi-cli/actions/runs/47447330016)

Set the repository and open release PR number. During development use only the authorized rehearsal repository.

```sh
repo=OWNER/REPO
pr=NUMBER
sha=$(gh pr view "$pr" -R "$repo" --json headRefOid --jq .headRefOid)
gh workflow run contributor-checks.yml -R "$repo" --ref changeset-release/main \
  -f pr="$pr" -f expected_sha="$sha"
gh run list -R "$repo" -w contributor-checks.yml --branch changeset-release/main \
  --event workflow_dispatch --commit "$sha" --json databaseId,headSha,status,conclusion,url
python3 scripts/verify-rc-evidence.py --repo "$repo" --pr "$pr"
```

The verifier exits zero and prints the full SHA and attempt URL when all required jobs, steps and reports are present for the latest dispatch at the current head. Open the Actions summary and download that attempt’s `planning-conformance-N` and `schema-compatibility-N` artifacts. The case report identifies the binary, case IDs, failures, unsupported elections and insufficient inputs. The schema report identifies the candidate and previous published release commits, validator versions, catalog size and differences requiring review. The baseline includes published prereleases. A missing baseline holds the gate.

Read request differences from the perspective of an existing caller and result differences from the perspective of an existing consumer. For example, adding an optional request field to a closed object allows a new input. Adding `archived` to a result object that was closed in the published schema can cause an existing client to reject the response. The latter requires compatibility review even when the candidate validates its own live result. Check the schema path and the published contract before changing the candidate.

Inspect the commit’s check runs and the PR’s configured required checks as well. A permission error reading branch rules leaves their configuration unverified.

```sh
gh api --paginate "repos/$repo/commits/$sha/check-runs" \
  --jq '.check_runs[] | [.name,.head_sha,.conclusion,.details_url]'
gh pr checks "$pr" -R "$repo" --required
```

If the verifier reports a missing run, check the default branch and refresh the candidate. For a moved head, read the new SHA and dispatch again. For a failed, skipped, cancelled or incomplete attempt, open the failing step, correct the cause and dispatch the full workflow for the live head. A partial rerun can leave jobs and artifacts on different attempts. Expired evidence requires a fresh dispatch. Investigate any reported compatibility change or financial mismatch before promotion.

Record the verifier’s SHA and attempt URL in the independent review. Recheck immediately before promotion, along with green main CI, incident status, configured required checks, the generated changelog and calculation-impact notes. Apply the existing release captain approval requirements for stable promotion, breaking changes, signing, repository visibility and Homebrew.

## Calculation compatibility

The engine, Go packages and CLI ship as one Go module. Pin the Git tag for the release you use. The root package's `engine.Version()` and `planfi version` report its embedded release number. The JSON envelope's `apiVersion`, storage layout and tax rules have their own meanings. A local edit or fork can retain the embedded number, so record the exact source revision and any local changes when distributing a custom build.

| Change to a released calculation | Changeset |
| --- | --- |
| A correction makes an existing calculation match its documented behavior | Patch. Identify the affected inputs and show the old and corrected results. |
| An optional method or assumption adds a capability and preserves existing calls and defaults | Minor. Show how to opt in and how the result changes when selected. |
| A change alters documented units, meaning, or the default calculation method for existing callers | Breaking. From v1 onward, use a major bump and provide a migration example. While targeting v0, select a minor bump and label the change **Breaking** in the release notes, including during the RC cycle. Reserve a major bump for a deliberate move to v1. |

A change to bundled rates, rules or market history can move results with identical caller inputs. Identify the old and new editions, affected dates and plans, and show a representative result. Use the same compatibility test above when the change also modifies the method or its defaults.

Every calculation changeset must answer **“Could this upgrade change a user's answer?”** in its published summary. Start the paragraph with `Calculation impact:`. CI checks for this paragraph in a changed, pending note when a PR touches the core calculation paths. Reviewers verify the numerical claim and apply the same convention to changes elsewhere that affect results. If yes, identify the affected plans, supply a worked before-and-after using synthetic inputs, and explain any action callers should take. If no, say which behavior stays equivalent and how it was checked. An independently derived regression test should cover the worked case. Review the generated Changesets release PR for the intended version and the calculation notes before tagging.

For example, a hypothetical correction to a documented monthly fee could use the following wording. “Calculation impact: Plans with a $5 monthly fee previously deducted $55 across twelve charged months. They now deduct $60. Recalculate saved forecasts that include the fee.” A patch is appropriate because twelve charges were already the documented behavior.

## Freeze the upgrade and receipt replay corpus

The checked-in golden fixture corpus under `testdata/upgrade-corpus/` pins synthetic SQLite snapshots across historical schema versions (`legacy-pre-v1`, `v6-pre-inventory`, and `v0.1.0-schema12`) alongside frozen forecast receipts (`receipts/v6-scenario.receipt.json`, `receipts/v7-inventory.receipt.json`, and retired or mismatched version controls). Every PR runs `TestUpgradeCorpusStorage` and `TestUpgradeCorpus` in CI to verify read-only pre-upgrade inspection, transparent migration to the current schema version, `ops verify-household` integrity, exact-cent Go/CLI parity across all household domains, legacy revision conflict preservation, and deterministic receipt replay or `incompatible_version` rejection.

Freeze a new corpus snapshot or refresh pinned receipts whenever cutting a minor/major release, bumping the SQLite schema version (`internal/storage/db.go`), or intentionally changing `TaxRulesVersion` / receipt format:

1. **Regenerate or add the snapshot deterministically** using the opt-in test flag (never mutate checked-in fixtures manually or from a real household database):
   ```sh
   go test -count=1 ./cmd/planfi -run '^TestUpgradeCorpus$' -update-upgrade-corpus
   ```
   When preserving an existing release's SQLite file across future schema bumps, keep prior snapshots immutable under `testdata/upgrade-corpus/<prior-version>/` and add a new snapshot directory for the new schema/release rather than overwriting historical binaries.
2. **Verify single-file compaction and clean UTF-8/LF manifests**: confirm every `.sqlite` fixture was finalized with `PRAGMA journal_mode=DELETE; VACUUM;` with zero `-wal` or `-shm` sidecar files, and confirm every `manifest.json` and `.receipt.json` uses UTF-8 without BOM, LF line endings, and exact-cent USD strings (never raw JSON floats).
3. **Understand cross-release receipt behavior**: during automated Changesets version bumps (for example `0.1.0-rc.28` -> `0.1.0-rc.29`), `TestUpgradeCorpus` still generates live v6/v7 receipts from the golden SQLite copy and asserts byte-identical rows against the pinned receipts (catching calculation drift), while static receipts whose `engineVersion` or `taxRulesVersion` differs from the candidate binary are asserted to fail deterministically with `incompatible_version`. Re-running `-update-upgrade-corpus` when freezing a release re-pins `v6-scenario.receipt.json` and `v7-inventory.receipt.json` to the new `cmd/planfi/VERSION` and `TaxRulesVersion`.
4. **Update `release-files.txt` and verify packaging**: register every new fixture and test file in `release-files.txt` and run:
   ```sh
   python3 scripts/package-release.py --check-sources
   go test -race -count=1 ./internal/storage/... ./cmd/planfi -run 'UpgradeCorpus'
   ```
5. **Audit privacy**: confirm all household names, account IDs, tickers, dates, and balances remain 100% synthetic (for example "Alder Household", `SYNTH-US`, `alder-*` IDs) with zero personal data, emails, credentials, or local filesystem paths.

## Build all six targets

Use Python 3.9 or later and the exact Go patch version in `go.mod`. Go needs access to the dependencies pinned in `go.sum` during the first source build. A populated module cache supports offline rebuilding with `GOPROXY=off`. The runtime executable needs only the extracted binary.

```sh
python3 scripts/package-release.py
```

The script stages the files named in `release-files.txt`, runs tests and vet, and builds for macOS, Linux and Windows on amd64 and arm64 with CGO disabled. The bundled version comes from `cmd/planfi/VERSION`. The version appears in archive names and in the output of `planfi version`.

The packager runs a first-launch test of the executable for the build host. All archives and `SHA256SUMS` appear in `dist/<version>/` when that test passes. Use `--output DIRECTORY` to choose another parent. Rebuilding the same version into an existing directory checks that the files agree. A different candidate can be built in a fresh output directory.

To compare two builds, use the same Go, target settings, Python and compression library. ZIPs have fixed metadata and sorted entries. Binaries omit local source paths, repository information and build IDs.

## Test a packaged binary on each OS

Copy the release directory and extracted source to the target host. Run the following command with the release directory as its argument.

```sh
python3 scripts/smoke-release.py "dist/$(cat cmd/planfi/VERSION)"
```

In Windows PowerShell, use `py -3 scripts/smoke-release.py "dist/$(Get-Content cmd/planfi/VERSION)"`. The script selects the native OS and CPU, verifies the archive against `SHA256SUMS`, extracts the binary and checks its release version. It creates an isolated temporary household, starts Invest, creates a Budget balance, links it to an Invest scenario, forecasts, unlinks and verifies the original assumption. It also verifies a private household backup and confirms that checking a missing backup fails without creating a file. Run it separately on each native target. An Apple silicon Mac with Intel translation installed can also exercise the Intel archive with `--arch amd64`.

On macOS, Linux or another host with the corresponding utilities, verify all seven archive checksums from within the release directory.

```sh
shasum -a 256 -c SHA256SUMS
```

On Linux, `sha256sum -c SHA256SUMS` is equivalent. For one archive on Windows, use `Get-FileHash -Algorithm SHA256 <archive.zip>` in PowerShell and compare it to the matching entry in `SHA256SUMS`.

## Optional project signatures

A release maintainer with a project-owned SSH release key can sign the checksum manifest locally. The project can publish its public key under a project label without embedding a personal name in the signature. Keep the private key outside the source and release directories.

```sh
python3 scripts/package-release.py --sign-key /path/to/project-release-key
```

This adds `SHA256SUMS.sig` using OpenSSH’s `planfi-release` signature namespace. To verify, obtain the project’s public key through a trusted channel. Create an `allowed_signers` file with a line containing `planfi-release`, a space, the key type and the public key. Run the verification command from the release directory.

```sh
ssh-keygen -Y verify -f allowed_signers -I planfi-release -n planfi-release -s SHA256SUMS.sig < SHA256SUMS
```

Run the checksum check after verifying the signature. The checksum signature authenticates archives to users who trust that project key. macOS Gatekeeper and Windows publisher verification use separate platform credentials. During local testing, the Go-built macOS arm64 binary had an ad-hoc signature. Run the smoke test with `--assess-publisher` on macOS and Windows to require Gatekeeper acceptance or a valid Authenticode signature. Before public distribution, also launch a browser-downloaded archive on a fresh host to exercise the OS download and quarantine experience.

## Rehearse public installation

After the CLI and Homebrew tap are public and the formula points at the intended tag, run the **Anonymous public install rehearsal** workflow on main. Enter the release version without its leading `v`. The job uses a fresh macOS runner, checks the anonymous repository metadata and website link, verifies the ZIP checksum, installs the pinned Go module through the public proxy, and installs the tap formula. Each binary must report the same version and reproduce the README forecast. Keep the successful run URL with the release. During private preview the anonymous repository check is expected to fail.
