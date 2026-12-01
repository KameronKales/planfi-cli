---
name: planfi-release-audit
description: Check a PlanFi source and binary release for unexpected files, household data exposure, reproducibility and first-launch behavior. Use for package privacy reviews or release readiness.
---

# Audit a PlanFi release

Identify the version, corresponding checkout or tag, and exact distribution directory. Review `release-files.txt` and candidate changes to fixtures, docs, media, embedded datasets and generated files. Establish the origin of example data. Public author attribution and real household financial data are separate concerns. Report a finding by relative location and category. Keep personal values out of output.

From this skill directory, run the [read-only archive checker](scripts/check_archives.py) against the matching checkout and a release directory containing `SHA256SUMS`:

```sh
python3 scripts/check_archives.py /path/to/cli /path/to/dist/VERSION
```

The checker compares the source ZIP to the manifest, compares packaged support files byte for byte, and checks archive names, required members and checksums. For executables and generated `RUNTIME-NOTICES.txt`, the checker verifies presence, nonempty contents and ZIP integrity. Compare both with an independent build for each platform to establish provenance. Inspect the contents and origin of allowlisted fixtures and media separately. Use a trusted signing identity to authenticate signed checksums when available. Use repository instructions in `docs/releases.md` and a new output directory for the independent build.

From the CLI checkout, use `scripts/smoke-release.py` for the current native platform. For a published candidate, inspect the actual release assets, test a pinned Go consumer with no local module replacement, and compare the Homebrew formula to those asset hashes when those paths are in scope. Record OS and architecture for native checks. Record signing or notarization separately. For a repository visibility review, also inventory reachable commits and tags, retained pull request refs and hosted release assets. Report that scope separately from the archive result.

Changesets, signing, publishing, visibility changes and deleting history have separate effects. A request to audit an archive only authorizes the checks. For an authorized promotion, track the exact reviewed head, release tag and native workflow before reporting success. Report what you inspected, any excluded data or artifact classes, and the specific condition for resolving an outstanding finding.
