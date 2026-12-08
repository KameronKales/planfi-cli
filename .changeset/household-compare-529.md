---
"planfi-cli": minor
---

Connect `compare-529-funding` to saved household 529 investment accounts and ledgers via the new read-only `(*planning.Household).Compare529Funding` method and optional `accountId` request field (`householdAccess: "read"`), while adding first-class single-owner `kind: "529"` accounts with optional `openedOn` and `contributionBasis` fields (plus `--opened-on` and `--contribution-basis` flags on `planfi invest accounts add`) and keeping standalone inline calls 100% backward-compatible without opening or creating `--db`.

Calculation impact: Zero numeric change for existing inline `planning.Compare529Funding` or `planfi --json ops compare-529-funding` callers and existing saved investment accounts (`result.account` is omitted when `accountId` is not supplied). Saved-household calls execute the same core engine in one read-only snapshot, rolling basis forward from the newest verified statement `contributionBasis` or `$0.00` closing statement anchor strictly across external contribution deposits in `(anchorDate, asOf]`, guarding against stale pre-flow balances, honoring explicit inline overrides (including observable `$0.00` values), and surfacing cause-specific `/openingBasis` `missing_evidence` diagnostics whenever ledger history is incomplete without ever inferring `rollover.seasonedBalance` or `rollover.accountOpenedOn`.
