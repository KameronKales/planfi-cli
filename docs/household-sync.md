# Synchronize a cached household across domains

PlanFi is a local-first engine. Host applications synchronize local UI caches and multi-editor clients by polling snapshot-consistent state digests and passing observed revisions back on every write. PlanFi does not run a background daemon or push notifications; host applications choose authentication, transport, and polling cadence.

Run `planfi guide household-sync` to read this guide offline from the installed binary.

## Poll all domains in one snapshot

Call `ops household-state` (or `(*planning.Household).StateSummary(ctx)` in Go) to read deterministic record counts, SHA-256 content digests, and per-entity revision maps inside a single consistent read transaction.

Start with a fresh temporary SQLite database and mutate Budget, Scenarios, Accounts, Quotes, and Currency in sequence:

```sh
db="$(mktemp -d)/household.sqlite"

# 1. Baseline empty snapshot
printf '%s\n' '{}' | planfi --db "$db" --json ops household-state

# 2. Mutate Budget (only result.budget and result.digest advance)
printf '%s\n' '{"date":"2026-01-01","amount":{"currency":"USD","amount":"1000.07"}}' \
  | planfi --db "$db" --json ops set-opening-cash
printf '%s\n' '{}' | planfi --db "$db" --json ops household-state

# 3. Mutate Scenarios (result.scenarios and result.scenarioRevisions.base advance)
plan="$(planfi invest example plan)"
printf '{"scenario":"base","plan":%s}\n' "$plan" \
  | planfi --db "$db" --json ops create-scenario
printf '%s\n' '{}' | planfi --db "$db" --json ops household-state

# 4. Mutate Accounts (result.accounts and result.accountRevisions.broker advance)
printf '%s\n' '{"account":{"id":"broker","name":"Brokerage","kind":"brokerage","owners":["Juniper"],"institution":"Example","asOf":"2026-01-31","balance":{"status":"known","value":{"currency":"USD","amount":"25000.09"}},"holdings":[{"name":"Cash","assetClass":"cash","value":{"currency":"USD","amount":"25000.09"}}]}}' \
  | planfi --db "$db" --json ops save-investment-account
printf '%s\n' '{}' | planfi --db "$db" --json ops household-state

# 5. Mutate Quotes (only result.quotes and result.digest advance)
printf '%s\n' '{"items":[{"symbol":"TEST","price":{"currency":"USD","amount":"42.125"},"asOf":"2026-01-15T16:00:00Z","source":"synthetic"}]}' \
  | planfi --db "$db" --json ops save-quotes
printf '%s\n' '{}' | planfi --db "$db" --json ops household-state

# 6. Mutate Currency with optimistic concurrency (only result.currency and result.digest advance)
printf '%s\n' '{"currency":"EUR","expectedCurrency":"USD"}' \
  | planfi --db "$db" --json ops set-reporting-currency
printf '%s\n' '{}' | planfi --db "$db" --json ops household-state
```

If `result.digest` matches your cached snapshot, nothing in the household changed and you can skip all domain refreshes. When `result.digest` advances, compare each per-domain digest and refresh only the domains that moved:

| `HouseholdState` field | Tracks | Refresh on change |
| --- | --- | --- |
| `digest` | Overall SHA-256 across all domains | Fast no-op check before comparing individual domains |
| `budget` | Opening cash, schedules, overrides, reconciliations, bank postings, envelopes, and loans | `ops budget-records`, `ops budget-month`, `ops budget-calendar`, or incremental `ops bank-register-changes` |
| `scenarios` / `scenarioRevisions` | Saved plans, assumptions, and scenario revisions by ID | `ops list-scenarios`, `ops get-scenario` for IDs whose revision changed |
| `accounts` / `accountRevisions` | Investment account inventory, holdings, flows, and account revisions by ID | `ops list-investment-accounts`, `ops get-investment-account` for IDs whose revision changed |
| `quotes` | Saved dated security price observations | `ops list-quotes` |
| `currency` | Reporting currency setting, FX rates, and native-currency budget records | `ops household-currency-report` |
| `reference` | Bundled/imported market history and reference data | Re-run projections or backtests that depend on saved history |
| `householdEntities` | Versioned household entities (`person`, `trust`, `llc`, `estate`) and revision history | Reload household entity records when ownership state changes |
| `estateInstruments` | Versioned estate instruments (trusts, wills, POAs) and revision history | Reload estate instrument records when ownership state changes |
| `ownershipEdges` | Versioned asset ownership titling, shares, and beneficiary designations and revision history | Reload ownership edge records and re-run ownership audits |
| `documents` | Active versioned `DocumentRef` metadata records (current state only; revision history is not scanned on current-state reads) | Reload document provenance records and re-run document freshness checks |
| `advisors` | Active versioned `AdvisorContact` records (current state only; revision history is not scanned on current-state reads) | Reload trusted advisor contact records |
| `otherAssets` | Active versioned `OtherAsset` records (current state only; revision history is not scanned on current-state reads) | Reload alternative/private asset records |
| `insurancePolicies` | Active versioned `InsurancePolicy` records (current state only; revision history is not scanned on current-state reads) | Reload household insurance policy records |
| `householdMandate` | Active singleton versioned `HouseholdMandate` record (current state only; revision history is not scanned on current-state reads) | Reload household mandate and policy compliance evaluation |
| `changeProposals` | Active versioned `ChangeProposal` records (current state only; revision history is not scanned on current-state reads) | Reload staged/committed/rejected change proposals |
| `decisionRecords` | Active versioned `DecisionRecord` records (current state only; revision history is not scanned on current-state reads) | Reload household decision ledger records |
| `exceptionStates` | Active versioned `ExceptionState` records (current state only; revision history is not scanned on current-state reads) | Reload quiet-mode exception suppression records |
| `monthlyCloses` | Active versioned `MonthlyClose` records (current state only; revision history is not scanned on current-state reads) | Reload closed-month balance sheet snapshots and net worth bridges |
| `dataSources` | Active versioned `DataSource` registry records (current state only; revision history is not scanned on current-state reads) | Reload bound external data sources and per-domain authority precedence |
| `syncCoverages` | Active versioned `SyncCoverage` watermarks (current state only; revision history is not scanned on current-state reads) | Reload per-source/per-domain sync coverage and freshness status |
| `sourceRecords` | Active versioned `SourceRecord` ingestion lifecycle rows (current state only; revision history is not scanned on current-state reads) | Reload pending/posted/expired source provenance records |
| `householdGoals` | Active versioned `HouseholdGoal` planning records (current state only; revision history is not scanned on current-state reads) | `ops list-household-goals`, `ops get-household-goal`, or `ops evaluate-goal-feasibility` |
| `householdLifeEvents` | Active versioned `HouseholdLifeEvent` planning records (current state only; revision history is not scanned on current-state reads) | `ops list-life-events`, `ops get-life-event`, or `ops compose-life-events` |
| `baselinePlans` | Active versioned `BaselineFinancialPlan` planning records (current state only; revision history is not scanned on current-state reads) | `ops get-baseline-plan`, `ops list-baseline-plan-revisions`, or `ops evaluate-baseline-plan` |
| `taxYearPositions` | Active versioned `TaxYearPosition` tax-year records (current state only; revision history is not scanned on current-state reads) | `ops get-tax-year-position`, `ops list-tax-year-positions`, or `ops project-tax-year-position` |
| `privateBusinessK1s` | Active versioned `PrivateBusinessK1` pass-through K-1 records (current state only; revision history is not scanned on current-state reads) | `ops get-private-business-k1`, `ops list-private-business-k1s`, or `ops project-tax-year-position` |
| `evidenceRefs` | Active versioned `EvidenceRef` field-level document/source evidence records (current state only; revision history is not scanned on current-state reads) | Reload field-level evidence records and conflict/verification views |
| `extractionIntakes` | Active versioned `ExtractionIntake` document extraction provenance records (current state only; revision history is not scanned on current-state reads) | Reload document extraction intake records and unextracted-field coverage |
| `closePolicy` | Active versioned singleton `ClosePolicy` autonomous monthly close calendar/SLO configuration (current state only; revision history is not scanned on current-state reads) | Reload autonomous close policy via `(*planning.Household).GetClosePolicy` |
| `standingAuthorizations` | Active versioned `StandingAuthorization` routine-maintenance grants (current state only; revision history is not scanned on current-state reads) | Reload standing authorization grants via `(*planning.Household).ListStandingAuthorizations` / `GetStandingAuthorization` |
| `standingAuthUsages` | Immutable revision-1 `StandingAuthorizationUsage` consumption receipts (current state only; revision history is not scanned on current-state reads) | Reload cumulative standing-authorization materiality consumption receipts |

### Incremental change polling (`household-changes`) and post-close drift

Pass a previously observed `HouseholdState` digest token to `ops household-changes` (or `(*planning.Household).StateChanges(ctx, req)`) to receive targeted `changedDomains` without re-reading unchanged domains.

Overall digest calculation (`computeHouseholdOverallDigest`), incoming snapshot checksum validation (`sinceDigestMatchesOwnDomains`), domain diffing (`diffHouseholdDomains`), and token reconciliation (`digestMatchesHouseholdState`) all iterate one canonical ordered 35-domain `householdStateDomains` descriptor table:

- **17 base domains (`optional: false`):** `budget`, `bank`, `envelopes`, `loans`, `scenarios`, `accounts`, `quotes`, `currency`, `reference`, `reviews`, `householdEntities`, `estateInstruments`, `ownershipEdges`, `documents`, `advisors`, `otherAssets`, and `insurancePolicies`. These domains are always included in the overall SHA-256 digest and are never omitted during token reconciliation.
- **18 post-base optional domains (`optional: true`):** `householdMandate`, `changeProposals`, `decisionRecords`, `exceptionStates`, `monthlyCloses`, `dataSources`, `syncCoverages`, `sourceRecords`, `householdGoals`, `householdLifeEvents`, `baselinePlans`, `taxYearPositions`, `privateBusinessK1s`, `evidenceRefs`, `extractionIntakes`, `closePolicy`, `standingAuthorizations`, and `standingAuthUsages`.

Before calculating incremental deltas, `ops household-changes` validates `since.digest` against `since`'s own canonical per-domain digests via `sinceDigestMatchesOwnDomains`: every non-optional base domain must be present with a non-empty digest and non-negative count, while any `optional: true` domain omitted in an older or out-of-order capability token (`DomainState{}`) is excluded from the token's canonical domain set. Any invalid checksum, corrupted domain digest, or missing base domain fails closed immediately to `fullResyncRequired: true` with empty delta lists—even when real household writes occurred after the snapshot was taken. Once the incoming token is verified, `digestMatchesHouseholdState` compares `since.digest` against the current snapshot (fast-pathing direct equality and otherwise projecting `now` over the same incoming domain set when omitted optional domains remain empty). This single descriptor-driven mechanism preserves backward compatibility and incremental polling for authentic pre-C5, pre-C6, pre-C7, pre-A1, pre-C10, pre-C11, pre-A3, and arbitrary out-of-order capability tokens without triggering spurious `fullResyncRequired`, while reporting exact incremental `changedDomains` whenever any base or optional domain mutates (and recording immutable entries across all 31 `audit-log` domains including `"baseline-plan"`, `"close-policy"`, `"data-source"`, `"evidence-ref"`, `"extraction-intake"`, `"household-goal"`, `"household-life-event"`, `"private-business-k1"`, `"source-record"`, `"standing-authorization"`, `"standing-authorization-usage"`, `"sync-coverage"`, and `"tax-year-position"`).

Each persisted `MonthlyClose` freezes strictly the 21 canonical financial domain digests at close time—intentionally excluding `monthlyCloses`, A1 metadata domains (`dataSources`, `syncCoverages`, `sourceRecords`), C10 forward-planning domains (`householdGoals`, `householdLifeEvents`, `baselinePlans`), C11 tax-year evidence domains (`taxYearPositions`, `privateBusinessK1s`), C11 field-level evidence/intake provenance domains (`evidenceRefs`, `extractionIntakes`, Financial Case 6), and A3 close-policy/standing-authorization governance domains (`closePolicy`, `standingAuthorizations`, `standingAuthUsages`)—so `ops monthly-close-status` detects any post-close financial ledger edit (`changedSinceClose: true` and exact `changedDomainsSinceClose`) while subsequent A1 bookkeeping, forward-looking C10 planning edits, C11 tax-year filings, C11 evidence/intake recordings, or A3 policy/grant/usage writes never trigger spurious drift on an already-closed month.

## Recover from `revision_conflict` across domains

Household write operations support optimistic concurrency so concurrent editors never silently overwrite each other. A rejected write exits `1`, leaves stored state and `ops household-state` completely unchanged, and returns a structured JSON envelope with `error.code` equal to `"revision_conflict"`.

### Reporting currency (`expectedCurrency`)

A fresh household defaults to `"USD"`. Supply `expectedCurrency` on `ops set-reporting-currency` to verify no other writer changed the reporting currency since you last read it. Omitting `expectedCurrency` preserves unconditional overwrite behavior.

```sh
db="$(mktemp -d)/household.sqlite"

# Fresh household defaults to USD; guarded update to EUR succeeds.
printf '%s\n' '{"currency":"EUR","expectedCurrency":"USD"}' \
  | planfi --db "$db" --json ops set-reporting-currency

# Stale writer still expecting USD gets exit 1, error.code="revision_conflict",
# and error.pointer="/expectedCurrency". Stored currency stays EUR.
printf '%s\n' '{"currency":"GBP","expectedCurrency":"USD"}' \
  | planfi --db "$db" --json ops set-reporting-currency || true

# Reload the current reporting currency, confirm the change, and retry with EUR.
printf '%s\n' '{"asOf":"2026-01-31"}' \
  | planfi --db "$db" --json ops household-currency-report
printf '%s\n' '{"currency":"GBP","expectedCurrency":"EUR"}' \
  | planfi --db "$db" --json ops set-reporting-currency
```

An unsupported ISO code in `expectedCurrency` fails fast with `error.code` equal to `"invalid_input"` and `error.pointer` equal to `"/expectedCurrency"`.

### Budget, scenarios, and investment accounts

Apply the same reload-and-retry loop for every revisioned record:

- **Budget (`revision` string):** Read current revisions with `ops budget-records` and pass `revision` to `ops set-opening-cash`, `ops save-entry`, `ops delete-entry`, `ops set-bill-override`, and `ops reconcile-month`.
- **Scenarios (`revision` integer):** Read `scenarioRevisions[id]` from `ops household-state` (or `ops get-scenario`) and pass `revision` to `ops edit-scenario`, `ops fork-scenario`, `ops archive-scenario`, and `ops use-budget-cash`.
- **Investment accounts (`revision` integer):** Read `accountRevisions[id]` from `ops household-state` (or `ops get-investment-account`) and pass `revision` to `ops save-investment-account`, `ops archive-investment-account`, brokerage activity postings, and `ops import-brokerage-statement`.

```sh
db="$(mktemp -d)/household.sqlite"
plan="$(planfi invest example plan)"
printf '{"scenario":"base","plan":%s}\n' "$plan" \
  | planfi --db "$db" --json ops create-scenario

# Editor A advances base from revision 1 to revision 2.
printf '%s\n' '{"scenario":"base","revision":1,"path":"years","value":12}' \
  | planfi --db "$db" --json ops edit-scenario

# Editor B submits stale revision 1 -> revision_conflict (no state mutation).
printf '%s\n' '{"scenario":"base","revision":1,"path":"years","value":15}' \
  | planfi --db "$db" --json ops edit-scenario || true

# Editor B polls household-state (observes scenarioRevisions.base == 2) and retries.
printf '%s\n' '{}' | planfi --db "$db" --json ops household-state
printf '%s\n' '{"scenario":"base","revision":2,"path":"years","value":15}' \
  | planfi --db "$db" --json ops edit-scenario
```

## Combine with incremental bank register polling

When `budget.digest` advances, avoid reloading a full bank register by polling `ops bank-register-changes` with the saved destination `cursor`. See the [bank register changes guide](bank-register-changes.md) for cursor storage, upsert/removal semantics, and database-replacement rules.

## Go library usage

In Go, call `h.StateSummary(ctx)` and `h.SetReportingCurrency(ctx, ...)` directly against `memory`, SQLite, or PostgreSQL stores:

```go
state, err := h.StateSummary(ctx)
if err != nil {
	return err
}
_, err = h.SetReportingCurrency(ctx, planning.ReportingCurrency{
	Currency:         "GBP",
	ExpectedCurrency: "EUR",
})
if errors.Is(err, planning.ErrRevisionConflict) {
	// Reload current household currency, reconcile with the user, and retry.
}
```

## Cross-backend digest portability and sequential migration invariant

`StateSummary` canonicalizes JSON payloads before hashing, so identical household records produce byte-for-byte identical overall and per-domain digests across `memory`, SQLite, PostgreSQL, and `storage.Copy` migrations. Reset cached bank cursors and revision snapshots whenever an application switches households or restores a backup with a different write history.

SQLite schema migrations under `internal/storage/NNN.sql` (registered in `internal/storage/db.go`) follow a strict sequential numbering invariant: every new persisted domain must claim the next unused integer migration number without colliding with concurrent capability branches and append a single `optional: true` descriptor to `householdStateDomains`. Keeping SQLite migrations strictly sequential and digest compatibility descriptor-driven lets new household domains merge in any order without breaking existing `HouseholdState` tokens or requiring version-specific digest ladders. See the [storage guide](storage.md) and [operation contracts](operations.md).
