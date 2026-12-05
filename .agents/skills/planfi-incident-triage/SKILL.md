---
name: planfi-incident-triage
description: Stop the line on red main CI, cross-platform failures, flaky tests or conformance regressions, isolate the root cause, add a failing regression test first and ship a surgical fix or revert. Use when main CI fails, a conformance gate breaks or an unexpected regression appears across releases.
---

# Triage and recover from a PlanFi CI or regression incident

When `main` goes red or a conformance/release check fails in an autonomous factory, never pile new feature PRs onto a broken base. Stop feature intake and restore green `main` first.

## Stop-the-line protocol

1. **Freeze feature merges** and collect the exact failing job logs (`gh run view --log-failed`), commit SHA, OS/architecture, Go version and failing test or conformance case ID.
2. **Classify the failure:**
   - **Financial/conformance mismatch:** Hand numerical verification to `planfi-model-audit` / `planfi-financial-specialist` before changing any expected value. Never "fix" a conformance test by editing its expected number without independent proof.
   - **CLI / cross-platform trap:** Check Windows UTF-8/CRLF/BOM handling, `filepath.Join` vs `/`, PowerShell quoting, or missing `release-files.txt` entries.
   - **Storage / PostgreSQL / race condition:** Reproduce with `go test -race` and, where applicable, `PLANFI_TEST_POSTGRES`.
   - **Flaky timing / network dependency:** Eliminate wall-clock sleeps, nondeterministic map iteration or accidental external network calls.
3. **Bisect and minimize:** Use `git log` / `git bisect` to identify the exact introducing commit. If `main` has been broken for more than one cycle and a clean fix is non-trivial, open a clean `git revert` PR immediately to unblock the factory, then re-open the original ticket with the reproducer.
4. **Fix with test-first evidence:** Write the smallest failing unit/CLI test reproducing the incident, confirm it fails before the fix, apply the minimal surgical fix, and verify the full test suite, `go vet ./...`, conformance gate and `package-release.py --check-sources`.
5. **Close the loop:** Run `planfi-pr-reviewer` on the incident PR, merge, confirm `main` CI is green, and either add a deterministic regression test/lint rule directly OR append a 1-line entry to `docs/factory-learnings.md` with a follow-up promotion target so the failure class cannot silently recur.
