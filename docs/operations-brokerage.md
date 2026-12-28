# PlanFi Operations: Brokerage Accounts, Portfolio, Loans and Currency

Back to [Use PlanFi in your app](operations.md) (`planfi guide operations`).

## Investment account inventory

Open a household with `planning.Open` or `planning.WithStore`. Use the same request data and USD amounts with the typed CLI operations. The [account walkthrough](invest-brokerage.md#where-are-our-investment-accounts-held) includes a balance-only entry, optional holdings, a revision-checked edit, and an explicit forecast selection.

| Operation | Go method on Household | Input |
| --- | --- | --- |
| `save-investment-account` | `SaveInvestmentAccount(ctx, q)` | `SaveInvestmentAccountRequest{Account: account, Revision: revision}`; omit revision to create. |
| `list-investment-accounts` | `InvestmentAccounts(ctx, filter)` | `{}` or `owner`, `institution`, `kind`, `search`. |
| `get-investment-account` | `InvestmentAccount(ctx, idOrName)` | `{"account":"finch-former"}`. |
| `forecast-with-accounts` | `ForecastWithAccounts(ctx, q)` | `{"scenario":"baseline","accountIds":["joint-main","second"],"months":1}`. |

Get the packaged [account request](../examples/investment-account.json) using `planfi invest accounts example`. In Go, `planning.KnownBalance(planning.USDFromCents(0))` records an observed zero. A zero-value `planning.Balance` records an unknown amount. In a list result, `knownBalanceTotal` sums recorded balances and `unknownBalanceCount` reports missing amounts. Each itemized account has `itemizedValue` and `unitemizedBalance`; an unknown balance yields an unknown difference.

The development `forecast-with-accounts` operation accepts an optional `expectedRevisions` map from selected inventory ID to required revision. It can supply known prior-December balances for distinct modeled workplace plans and HSAs. The public Go call is `Household.ForecastWithAccounts`. The [account guide](invest-roth-workplace.md#project-workplace-accounts-and-medical-savings) includes a complete plan, mapping and expected results.

`Household.RebalanceWithAccounts(ctx, request)` and `ops rebalance-with-accounts` preview trades from the same snapshot of selected inventory accounts. Read `sources`, followed by `proposal.allocation` and `proposal.trades`. An incomplete position breakdown returns `missing` and omits the proposal. For taxable loss sales, PlanFi checks 30-day lookback same-symbol purchases across the entire household (including same-account DRIPs, cross-lot buys, and unselected Traditional/Roth IRAs, with IRC §1091(a) self-lot exclusion) and reports `washSaleDeferred: true` with `washSaleTreatment` (`taxable_deferral`, `ira_permanent_disallowance`, or `review_required`). [Runnable example and account fields](accounts.md#rebalance-the-accounts-on-your-statements).

### Capture selected accounts and Budget cash together

Call `ops forecast-with-accounts` with `scenario`, `months`, and `accountIds`. With a linked or copied Budget observation, `budgetCashSource` identifies the selector, kind, date, USD amount and revision. Its revision fingerprints the observed date, selector, kind and amount. The fingerprint changes when the observation changes. The per-account `sources` array records statement dates, amounts and saved inventory revisions. An independent cash assumption has no Budget source. A known zero retains its amount and source.

A projected or reconciled cash close must share the statement closing date. An opening observation precedes that day's transactions and aligns with the previous day's closing statement. An incompatible pair returns `invalid_input` pointing to the selected account, with both dates in the message.

For a portable result, pass the same request to `ops saved-forecast-receipt`. Its format-5 receipt includes `accountSources` and, when applicable, `budgetCashSource`, alongside the effective opening plan and monthly rows. Save the result object. Pass it to `ops replay-forecast` to reproduce each row offline. Receipts without a selection continue to use format 4. Go applications use `Household.ForecastWithAccountsReceipt(ctx, q)` with the same `planning.InventoryForecastRequest` as `ForecastWithAccounts`.

Run `./planfi guide example dated-household` with a development build whose `ops schema saved-forecast-receipt` includes `accountIds`. The February check counts a $500 transfer once. After a revised $800 brokerage valuation, the example captures $1,300, edits both cash and brokerage and verifies all 13 original rows. [CLI walkthrough](walkthroughs/dated-household.md)

Call `Household.InvestmentValuations(ctx, id)` or `ops investment-valuations` for every retained statement revision. `Household.SaveInvestmentFlow` / `ops save-investment-flow` takes a stable ID, date, positive USD amount and source and/or destination account ID. For example, record `{"id":"feb-deposit","date":"2026-02-01","toAccount":"birch","amount":{"currency":"USD","amount":"500.00"}}`. `Household.PortfolioPerformance` / `ops portfolio-performance` takes `accountIds`, `from` and `through`. Its account and household reports include USD gain, cumulative `timeWeightedReturn` and annualized ACT/365 `annualizedMoneyWeightedReturn`. Each rate has a separate reason field when unavailable (`unavailable` and `moneyWeightedUnavailable`, respectively). See the [worked example and flow conventions](invest-brokerage.md#how-much-of-my-balance-growth-came-from-investing).

The named IRA example uses `planfi ops forecast < examples/withdrawal-order.json`. Inspect each month’s `rmd.orderedDraws` and `retirementSpending.unmet`; saved household forecasts and offline receipts preserve the same account order and posted cash.

## Accept a combined forecast after reviewing its sources

The development `forecast-with-accounts` operation returns `sourceVersion`. To capture what a customer just reviewed, pass that object unchanged as `expectedSourceVersion` on the same `forecast-with-accounts` or `saved-forecast-receipt` request. The engine checks the scenario, effective Budget cash and selected statement revisions and contents in one household read transaction. Go callers use `InventoryForecastRequest.ExpectedSourceVersion = &preview.SourceVersion`. A stale preview returns `revision_conflict` (`planning.ErrRevisionConflict` in Go). Recalculate without the precondition, display the new result, and ask the customer to accept it before trying again.

A projected monthly cash close is identified by the effective observation, including its selector, date, source kind and amount. Edits that leave that observation unchanged and changes to unselected statements keep the version usable. Changing a selected card’s reconciled entries, amount or date also invalidates the reviewed sources. A newly discovered posting can make a prior card close ineligible for a fresh capture. A new revision of the selected scenario or a selected investment statement requires a fresh review, even when the amount stays the same. Reordering the selected investment accounts preserves the version. Keep the customer's horizon and other request options with the preview. The version covers these household sources. To reproduce all original inputs, market observations and monthly rows return the saved receipt to `replay-forecast`.

Run `./planfi guide example accept-forecast` from the source checkout or full archive. The example opens with $1,349.50 in cash and $651 in two brokerage accounts. A $40 expense increase requires the app to refresh before accepting $1,960.50. The original $2,000.50 projection still replays. [Runnable consumer](walkthroughs/accept-forecast.md)

## Translate a native-currency statement

Use `ops save-investment-account` with the top-level `nativeStatement` described in the [investment guide](invest-brokerage.md#show-a-foreign-statement-in-usd). Its original amount, currency and quote are returned alongside `account.balance` by the save, account lookup and valuation history operations. `ops list-investment-accounts` accepts an optional inclusive `asOf` date. Go callers can use `NativeStatementBalance.ValueUSD(asOf)` directly, or supply the same evidence to `Household.SaveInvestmentAccount` and read as-of totals with `Household.InvestmentAccounts`. For an unquoted nonzero amount, check the boolean returned by `Balance.Value()` before using its USD value. [Runnable JSON input](../examples/native-currency-statement.json)

## Household reporting currency

Value cash, recorded liabilities and investments at closing rates, and compare native category budgets with spending converted on the posting date. [Household currency guide](household-currency.md)

For translated security gains, inspect `planfi ops schema currency-security-report`. The [dated security report](security-report-currency.md) works through the Go library, JSON CLI and private offline HTML.

## Brokerage trades, lots and tax-loss harvesting

`Household.PostBrokerageTrade` and `ops post-brokerage-trade` accept a `PostBrokerageTradeRequest` with account ID, observed revision, and a dated settled fill. The resulting `InvestmentAccountDetail` includes updated cash and holdings and an `execution` with the original terms, signed cash change, allocated sale basis and realized gain. Trade IDs are scoped to an account. Retried identical trades return their original detail. Pass `reconcileTrades: true` to `SaveInvestmentAccount` to compare an observed statement with the executed positions. See the [worked brokerage trade example](invest-brokerage.md#record-an-executed-trade).

For taxable statements, `forecast-with-accounts` and `saved-forecast-receipt` accept `brokerageAllocation.cashAnnualReturn`. The source records settled cash and the remainder invested at the scenario’s portfolio return. `rows[].brokerageCash` is included in net worth at its custodian. `rows[].cash` remains separate. [Worked example](invest-brokerage.md#forecast-brokerage-cash-at-its-own-return)

`ops transfer-brokerage-lot` moves one specified lot between same-owner taxable brokerage accounts in a single transaction. Both snapshots carry the original basis and acquisition date. The performance report shows the paired dollar value under `kind: "in-kind"`. [Account transfer example](invest-brokerage.md#move-shares-between-your-taxable-brokerages)

`ops screen-tax-loss-harvesting` and `Household.ScreenTaxLossHarvesting` inspect all active taxable brokerages in a single read transaction as of `asOf` (`YYYY-MM-DD`). Open tracked US-equity lots are priced solely from saved dated quotes whose UTC date equals `asOf` (preserving decimal unit prices and rounding once per lot half-cent up), omitting gain and break-even lots. Check `valuationStatus` before displaying `grossLoss`: any valuation diagnostic (`undated_account`, `older_statement`, `unitemized_balance`, `untracked_holding`, `missing_basis`, `missing_quote`, `stale_quote`, `future_quote`) sets `valuationStatus` to `"incomplete"` and `grossLoss` to `{"status":"unknown"}` while keeping individually evaluable rows. Each candidate flags matching purchases in `[lookbackFrom, asOf]` across saved household records (`buy`, `drip`, `lot`, `reported_date`) and optional caller-supplied `externalPurchases` (`accountId`, `accountKind`, `owners`, `symbol`, `date`, optional nonempty `eventId`, reported with `source: "external"`; repeating a saved household trade or lot `(accountId, eventId)` identity fails closed with `invalid_input`), distinguishes `taxable_deferral`, `ira_permanent_disallowance` (same single-owner Traditional/Roth IRA under Rev. Rul. 2008-5) and `review_required` (including spouse, other-owner, joint, or workplace-plan purchases), and reports `lookbackClearsOn` (`latestFlaggedDate + 31 days`) alongside `forwardWindowThrough` (`asOf + 30 days`). Optional disjoint `equivalentSymbolGroups` (for example `[["VTI", "VTSAX"]]`) match substantially identical symbols symmetrically across saved and external purchases (populating `conflicts[].symbol` when the conflicting ticker differs from the candidate lot) while preserving IRC §1091(a) self-lot exclusion; PlanFi never hardcodes an IRS substantially-identical ticker table. Omitting both optional fields produces byte-identical v1 output with `purchaseCoverage: "saved_same_symbol_only"`; supplying either or both reports `"saved_and_external_same_symbol"`, `"saved_with_equivalent_groups"`, or `"saved_and_external_with_equivalent_groups"` — unlisted outside accounts, missing date lists, options, ungrouped substantially identical securities and future activity are never certified. [Tax-loss harvesting guide](invest-brokerage.md#screen-saved-taxable-lots-for-unrealized-losses-and-recent-purchases) · [Runnable walkthrough](walkthroughs/tax-loss-harvesting-screen.md)

`ops project-capital-loss-carryforward` and `planning.ProjectCapitalLossCarryforward` project a stateless 1–40 year character-preserving IRC §1212(b) short-term and long-term capital-loss carryforward schedule completely offline (`householdAccess: "none"`). Run `planfi --json ops project-capital-loss-carryforward examples/project-capital-loss-carryforward.json` (or pipe `planfi ops sample project-capital-loss-carryforward`). Each year applies IRC §1222 same-character and opposite-character gain netting, then consumes remaining short-term loss before long-term loss up to the statutorily unindexed IRC §1211(b) ordinary-income cap (`$3,000.00` for `single`, `married_joint`, `head_of_household`; `$1,500.00` for `married_separate`), preserving ST/LT carryforward character indefinitely across the horizon and reconciling `openingTotalLoss + newTotalLosses == gainsOffset + ordinaryOffset + endingTotalLoss` to `$0.00` (`reconciliationDelta`) in every row and total. State tax, negative-taxable-income Schedule D worksheet adjustments, and Rev. Rul. 74-175 expiration at death are listed in `exclusions` and fail closed (`status: "unsupported"`) when requested via `requiredTaxTreatments` or when `startTaxYear < 2026`.

An eligible inherited taxable US-equity lot accepts `lot.acquisitionType: "inherited"` in `save-investment-account`. Preserve the actual `acquired` date and supply its documented `costBasis`. The statement, account-backed rebalance and posted sale recognize long-term character immediately. New sale receipts retain the declared provenance. Run `./planfi guide example inherited-stock`. [Taxable brokerage guide](invest-brokerage.md#sell-a-taxable-stock-lot-received-by-inheritance)

## Brokerage dividends

`post-brokerage-dividend` accepts an account ID, observed revision and a dividend with stable ID, payment date, paying equity symbol and positive USD amount. Optional `reinvestment` holds same-day shares, price and commission. The receipt records income, cash retained and new lot basis in one revision. Call `ops schema post-brokerage-dividend` for the request and result shapes. See the cash and reinvestment examples in [the Invest guide](invest-brokerage.md#cash-dividends-and-reinvestments).

For `post-brokerage-trade`, `post-brokerage-dividend` reinvestments, and itemized brokerage lots, supply `shares` as a JSON number with up to six fractional digits of value. For example, `0.25`, `0.250000` and `25e-2` denote the same quarter share. Brokerage fill and reinvestment prices use USD cents. The forecast and quote interfaces that use `UnitPrice` also support subcent prices. Retain the original decimal representation when integrating with a language whose default numeric decoder rounds large numbers. See [fractional brokerage lots](invest-brokerage.md#fractional-brokerage-lots) for cash rounding, Go migration and the runnable statement example.

## Same-security stock splits

Submit `{"account":"juniper","revision":3,"split":{"id":"issuer-split","date":"2026-01-15","symbol":"DEMO","newShares":2,"oldShares":1}}` to `post-brokerage-split`. The result contains one account revision and a `split.lots` array of original lot IDs and exact before/after quantities. The receipt records the ratio in lowest terms. Split, trade and dividend IDs share the same account-scoped namespace. See the two [worked stock-split statements](invest-brokerage.md#stock-splits-in-a-brokerage-account).

## Holding periods in saved taxable brokerages

`save-investment-account` and `rebalance-with-accounts` derive a tracked ordinary purchase lot's `term` from `lot.holdingPeriodStart` when present, or otherwise `lot.acquired`, as of the dated statement. For an IRC §1091 wash-sale replacement lot, preserve the actual purchase date in `lot.acquired`, record the current adjusted basis in `costBasis`, and supply optional `lot.holdingPeriodStart` (`YYYY-MM-DD`, on or before `lot.acquired`, per IRC §1223(3)) and optional nonnegative `lot.washSaleBasisAdjustment` (IRC §1091(d); may exceed current `costBasis` when subsequent adjustments such as nondividend distributions reduce basis). A later statement may supply previously absent `holdingPeriodStart` or `washSaleBasisAdjustment` on an existing lot whose shares, security, actual purchase date, and total basis still match without blocking subsequent sales or reconciliation, while established values remain protected against conflicting edits or silent removal. Both `screen-tax-loss-harvesting` and `post-brokerage-trade` use `lot.holdingPeriodStart` for `term` classification while retaining `lot.acquired` for 30-day wash-sale lookback detection; partial sales and in-kind transfers preserve `holdingPeriodStart` and allocate `washSaleBasisAdjustment` pro-rata, and splits retain both unchanged. In `post-brokerage-trade`, a new sale returns the original purchase trade date as `execution.acquired`, any tacked start date as `execution.holdingPeriodStart`, and the sale-date holding period as `execution.term` (`short` or `long`). Read these fields from `BrokerageExecution` in Go. Buys and historical sale receipts recorded by earlier clients omit them. Retrying an old trade preserves its original receipt. Statement-only securities use the supplied holding term. Plain settled USD needs only its value and asset class. Run `./planfi guide example brokerage-holding-period` for the dated sale and estimated-tax responses.

## Post an actual brokerage interest credit

`Household.PostBrokerageInterest`, `ops post-brokerage-interest` and `invest accounts interest` accept a `PostBrokerageInterestRequest` with the account ID, observed revision and an `interest` object. Supply stable `id`, credit `date` (YYYY-MM-DD) and positive USD `amount`. The returned `InvestmentAccountDetail.interest` contains the credit and its `cashChange`. The ID namespace includes dividends, trades and splits. An exact retry returns the first receipt; conflicting terms fail before a revision is written. Read `recordedInterestIncome` alongside `recordedDividendIncome` and `netExternalFlow` in `portfolio-performance`. In Go use keyed struct literals when constructing `InvestmentAccountDetail` or `InvestmentPerformance`. Run `./planfi guide example brokerage-interest`.

## Preview and atomically import a brokerage statement

`Household.PreviewBrokerageStatement` (`ops preview-brokerage-statement`, read-only) and `Household.ImportBrokerageStatement` (`ops import-brokerage-statement`, atomic write) batch-preview and import taxable USD brokerage statements in OFX/QFX (`INVSTMTMSGSRSV1`), built-in institution CSV presets, or mapped CSV onto an itemized taxable `brokerage` account (`us_equity` lots plus settled USD `cash`).

Supply `account`, observed `revision`, raw UTF-8 `statement` (up to `4 MiB`), and choose one format:
- **OFX/QFX investment statement (`INVSTMTMSGSRSV1`, omit both `csvPreset` and `csvMapping`):** Parses both OFX 1.x SGML (`OFXHEADER:100`) and OFX 2.x XML (`<?xml` / `<?OFX` / `<OFX>`) with strict DoS bounds (`4 MiB` payload, `32` XML nesting depth, `200,000` XML nodes, `10,000` transactions, and DTD directive rejection). Bank-only `BANKMSGSRSV1` and `CREDITCARDMSGSRSV1` payloads are rejected with `invalid_input` directing callers to `preview-bank-statement`.
  - Parses `INVTRANLIST` activities (`BUYSTOCK`, `SELLSTOCK`, `BUYMF`, `SELLMF`, `INCOME` `DIV`/`INTEREST`, and `REINVEST` `DIV`) using native `FITID` for zero-duplicate idempotent re-import across overlapping downloads. Short sales (`SELLSHORT`/`BUYTOCOVER`), capital-gain distributions (`CGLONG`/`CGSHORT`), tax-exempt income, tax withholding, reversals (`REVERSALFITID`), options/debt, and money-market sweeps (`SPAXX`/`VMFXX`/`SWVXX`) surface as `status: "unsupported-row"` with `ready: false`.
  - Resolves `SECLIST` `SECINFO` `UNIQUEID` → uppercase `TICKER` automatically, with optional caller-supplied `securityAliases` (`map[string]string`) overrides when `SECLIST` omits `<TICKER>`. Unresolved CUSIPs/UNIQUEIDs fail closed with `invalid_input`.
  - Reconciles aggregate `INVPOSLIST` share quantities and market values against post-import tracked lots per symbol in `BrokerageStatementResult.positionReconciliation` (`matched`, `share_mismatch`, `missing_in_account`, `missing_in_statement`, `excluded`) without ever fabricating synthetic per-lot acquisition dates or cost basis.
- Built-in institution `csvPreset`: `"fidelity"`, `"vanguard"`, `"schwab"`, or `"auto"` for fail-closed unambiguous header detection (mutually exclusive with `csvMapping`, up to `64` columns and `100,000` rows; supplying both or passing unrecognized/ambiguous headers under `"auto"` fails closed with `invalid_input` at `/csvPreset`). When `csvPreset` is supplied, `BrokerageStatementResult.csvPreset` echoes the resolved preset ID (`"fidelity"`, `"vanguard"`, or `"schwab"`). Go callers can also inspect built-in presets via `planning.BrokerageCSVPresets()` (deterministic sorted order) and `planning.DetectBrokerageCSVPreset(statement)`.
  - **Fidelity (`fidelity`):** Skips leading blank/metadata preamble rows and trailing disclaimer/download-timestamp rows; maps `Run Date`, `Action` (`YOU BOUGHT`, `YOU SOLD`, `DIVIDEND RECEIVED`, `REINVESTMENT`, `INTEREST EARNED`), `Symbol`, `Description`, `Quantity`, `Price ($)`, `Commission ($)`, `Fees ($)`, `Accrued Interest ($)`, and `Amount ($)` using exact-cent US currency parsing; flags `SPAXX`/`SPAXX**` sweeps, bond accrued interest, and non-equity actions as `unsupported-row`.
  - **Vanguard (`vanguard`)** accepts Transactions exports and combined Holdings and Transactions exports. Transactions use `Trade Date`, `Transaction Type`, `Symbol`, `Shares`, `Share Price`, `Transaction Description`, `Commission Fees`/`Commissions and Fees`, `Investment Name`, and `Principal Amount`/`Net Amount` alongside `Account Number`. Each opening lot requires a populated acquisition date (`Acquisition Date`, `Acquired Date`, or `Purchase Date`) and a reported total lot basis (`Cost Basis`, `Total Cost`, or `Basis`). If either is missing, preview returns `unsupported-row` and blocks import. The holding uses `Total Value` for market valuation, or shares times `Share Price` when the total is absent. All Vanguard rows must identify one source account across sections. A holding that shares a symbol and acquisition date with a buy or reinvestment requires reconciliation before import. Preview also flags `VMFXX` sweeps and unsupported non-equity or capital-gain actions.
  - **Schwab (`schwab`):** Skips leading banner header and trailing `Transactions Total` footer row; parses `$`/`,`/parenthesized currency amounts across `Date` (including `MM/DD/YYYY as of MM/DD/YYYY`), `Action` (`Buy`, `Sell`, `Cash Dividend`, `Qualified Dividend`, `Non-Qualified Dividend`, `Reinvest Shares`, `Bank Interest`), `Symbol`, `Description`, `Quantity`, `Price`, `Fees & Comm`, and `Amount`; flags `SWVXX` sweeps, split cash-only `Reinvest Dividend` rows (preventing dividend double-counting), and non-equity actions as `unsupported-row`.
- Or explicit `csvMapping` (`currency: "USD"`, `dateFormat`, `dateColumn`, `actionColumn`, optional `symbolColumn`, `descriptionColumn`, `referenceColumn`, `referencePolicy: "review_missing"`, `sharesColumn`, `priceColumn`, `commissionColumn`, `feesColumn`, `amountColumn`, `costBasisColumn`, `taxCharacterColumn`, `acquisitionTypeColumn`, `washSaleColumn`, `basisMethodColumn`, and `amountFormat: "plain" | "currency"`). Supported row actions are `opening_lot`, `buy`, `sell`, `dividend`, `drip`, and `interest`.

Under IRC §1012 and Treas. Reg. §1.1012-1(c), `lotReliefPolicy` defaults to `"spec_id"`: any sale without explicit `lotSelections` (`map[string][]BrokerageLotSelection`) returns `status: "needs-lot-selection"` and `ready: false` rather than silently assuming FIFO. Callers may pass explicit `lotSelections` (supporting partial fills across multiple lots with exact-cent basis and pro-rata commission conservation) or explicitly opt into `"fifo"`, `"lifo"`, or `"hifo"`. Money-market sweeps (`SPAXX`, `VMFXX`, `SWVXX`), mutual fund average-cost basis (Treas. Reg. §1.1012-1(e)), wash-sale basis adjustments (IRC §1091), and return-of-capital rows surface as `status: "unsupported-row"` with `ready: false` rather than mutating cash or cost basis.

Each preset treats a cash dividend and a reinvestment for the same symbol and date as ambiguous. Preview flags the pair for reconciliation, including when the other leg is already in the account history. A standalone DRIP records its dividend income once.

For CSV exports without a native confirmation ID column (including built-in institution presets, which automatically enforce `review_missing` with identical `rowToken`s under explicit preset vs. `"auto"`), preview emits per-line `referenceReview` tokens (`rowToken`, `candidateVersion`, `candidateFitIds`) and callers return explicit `rowReferences` (`CSVReferenceChoice`) without colliding identical same-day fills. All new activities and reference bindings execute inside one `household.Store.Update` transaction across memory, SQLite, and PostgreSQL: any malformed row, insufficient cash, invalid lot selection, or conflict rolls back atomically with zero partial revisions written. Re-importing an identical or overlapping statement reports `appliedCount: 0` for duplicates and leaves account revision, cash, and lots unchanged; conflicting terms for an existing activity ID fail closed with `status: "conflict"`.

See the synthetic worked fixtures [examples/brokerage-statement.json](../examples/brokerage-statement.json) (mapped CSV), [examples/brokerage-csv-presets.json](../examples/brokerage-csv-presets.json) (Fidelity, Vanguard multi-section Holdings + Transactions, and Schwab presets), and [examples/brokerage-ofx-statement.json](../examples/brokerage-ofx-statement.json) (OFX 1.02 SGML and overlapping OFX 2.20 XML with `securityAliases` and `INVPOSLIST` reconciliation): starting from `$10,000.00` settled cash, importing an opening lot (`10` sh `VTI` @ `$200.00`, acquired `2024-06-15`), buy (`5.5` sh @ `$240.10` + `$1.07` commission = `$1,321.62`), qualified dividend (`$42.15`), DRIP (`0.25` sh @ `$250.00` = `$62.50`), sweep interest (`$10.07`), and `12`-share sale at `$260.00` (`$1.20` commission, `$3,118.80` net proceeds) under `spec_id` or `fifo` relieving `10` sh from the opening lot (`$2,000.00` basis, `$599.00` long-term gain) and `2` sh from the January buy (`$480.59` basis, `$39.21` short-term gain) closes settled cash at `$11,849.40` with `3.5` sh (`$841.03` basis) remaining in the January lot and `0.25` sh (`$62.50` basis) in the DRIP lot. In [examples/brokerage-ofx-statement.json](../examples/brokerage-ofx-statement.json), adding `BUYMF` (`2` sh `VTSAX` @ `$125.00`, CUSIP `921908109` resolved via `securityAliases`) and `SELLMF` (`1` sh @ `$130.00`, `$5.00` short-term gain) closes OFX 1.02 settled cash at `$11,729.40` (and `$11,741.74` after the overlapping OFX 2.20 XML statement adds `$12.34` March interest with zero duplicates) while reconciling `INVPOSLIST` (`3.75` sh `VTI`, `1` sh `VTSAX`) as `matched`.

## Equity compensation grants and 2026 tax projections

Use `save-equity-grant`, `get-equity-grant`, `list-equity-grants`, `archive-equity-grant`, and `project-equity-comp` (`domain: "brokerage"`) to persist RSU, ISO, and ESPP grants with optimistic revision locking and project exact integer-cent 2026 federal tax and cash-flow impacts (`rulesVersion: "2026.7"`).

| Operation | Go method | Access | Input |
| --- | --- | --- | --- |
| `save-equity-grant` | `h.SaveEquityGrant(ctx, req)` | `write` | `{"grant":{...},"revision":0}` (omit `revision` to create at revision `1`; archived grants are immutable) |
| `get-equity-grant` | `h.GetEquityGrant(ctx, id)` | `read` | `{"id":"rsu-acme-2025"}` (returns archived grants as well) |
| `list-equity-grants` | `h.ListEquityGrants(ctx, filter)` | `read` | Optional `owner`, `symbol`, `kind` (`rsu`, `iso`, `espp`), `includeArchived` (default `false`); sorted by ascending `grant.id` |
| `archive-equity-grant` | `h.ArchiveEquityGrant(ctx, id, rev)` | `write` | `{"id":"rsu-acme-2025","revision":1}` |
| `project-equity-comp` | `planning.ProjectEquityComp(ctx, req)` / `h.ProjectEquityComp(ctx, req)` | `read` | Mutually exclusive `grantId` (saved via `--db`) or inline `grant`, plus `taxContext`, `event`, and optional `requiredTaxTreatments` |

### Runnable synthetic CLI and Go workflow

Run an inline RSU vesting projection immediately offline without opening a household database:

```sh
planfi ops sample project-equity-comp | planfi --json ops project-equity-comp
```

For the bundled synthetic grant (`rsu-acme-2025`, `250` shares vesting on `2026-02-15` at `$210.03` FMV for a `single` filer with `$180,000.00` baseline ordinary taxable income and `$0.00` prior supplemental wages), `project-equity-comp` returns `status: "complete"`, `grossVestValue: $52,507.50`, `federalOrdinaryTax: $15,060.40` (crossing 24% into 32%), `federalWithheld: $11,551.65` (22% statutory supplemental withholding), `withholdingGap: $3,508.75`, and `netAfterTaxValue: $37,447.10`.

To save a grant and project against the stored record without mutating its revision or `household-state`:

```sh
tmpdb="$(mktemp -u)/household.sqlite"
planfi ops sample save-equity-grant | planfi --db "$tmpdb" --json ops save-equity-grant
planfi --db "$tmpdb" --json ops project-equity-comp <<'EOF'
{
  "grantId": "rsu-acme-2025",
  "taxContext": {
    "taxYear": 2026,
    "filingStatus": "single",
    "baselineOrdinaryTaxableIncome": {"currency": "USD", "amount": "180000.00"},
    "priorSupplementalWages": {"currency": "USD", "amount": "0.00"}
  },
  "event": {
    "kind": "rsu_vest",
    "trancheIds": ["t1"],
    "vestFmv": {"currency": "USD", "amount": "210.03"}
  }
}
EOF
```

In Go, call `planning.ProjectEquityComp(ctx, req)` for an inline `Grant` (no datastore required) or open a household with `planning.Open` / `planning.WithStore`, call `h.SaveEquityGrant(ctx, saveReq)`, and call `h.ProjectEquityComp(ctx, req)` with `GrantID` set. Saved-grant results match inline results to the cent, adding `grantRevision`.

Supported 2026 events (`event.kind`):
- **`rsu_vest` (`IRC §83(a)`, `Treas. Reg. §31.3402(g)-1`):** Projects ordinary income, progressive 2026 federal tax, statutory `22%`/`37%` supplemental withholding across the `$1,000,000.00` cumulative cliff (or caller `withholdingRateBps` override), signed `withholdingGap`, and net after-tax value. Omitting both `trancheIds` and `shares` selects all tranches vesting in `taxYear`.
- **`iso_exercise_hold` (`IRC §§55–56`, `Pub. L. 119-21 §70107`):** Projects 2026 OBBBA AMT exposure (`$90,100` single / `$140,200` MFJ exemption with 50% phaseout at `$500,000` / `$1,000,000` AMTI, `$244,500` 26%/28% breakpoint, and standard deduction addback). For `4,000` shares at `$10.00` strike and `$85.00` exercise FMV (`single`, `$250,000.00` baseline ordinary taxable income), `amtExemption` phases down to `$57,050.00`, `amtOwed` is `$81,188.00`, and `totalCashOutlay` is `$121,188.00`.
- **`iso_qualifying_sale` (`IRC §422(a)(1)`, `IRC §1411`):** Projects LTCG and 3.8% NIIT when `saleDate` is strictly after both the 2-year grant anniversary and 1-year exercise anniversary (Rev. Rul. 66-5 calendar rule). Selling on or before either anniversary returns `status: "unsupported"` (`iso_disqualifying_disposition`).
- **`espp_sale` (`IRC §423(a)/(c)`, `IRC §421(b)`, `Treas. Reg. §1.421-2(b)(1)`):** Supports fractional `ShareQuantity` (up to 6 decimal places, e.g., `117.647059` shares). Qualifying sales cap ordinary income at the statutory offering discount (`$0.00` ordinary income on a loss); disqualifying sales recognize the full purchase-date spread as ordinary income even on a loss (`$988.24` tax on a `$75.00` disqualifying sale vs. `$0.00` tax one day later on a qualifying sale for the worked `espp-acme-2024h1` lot).

### Explicit exclusions and fail-closed boundaries

Every `project-equity-comp` response emits the sorted `exclusions` array:
`amt_credit_carryforward`, `capital_loss_deduction_limit`, `fica_payroll_tax`, `iso_disqualifying_disposition`, `itemized_deductions`, `qsbs_section_1202`, `section_83b_election`, and `state_tax`.

- Supplying any excluded code in `requiredTaxTreatments`, passing `taxYear != 2026`, passing `filingStatus: "married_separate"`, or selling an ISO on/before its qualifying anniversary returns `ok: true` with `status: "unsupported"`, populated `issues[]`, and all numeric projection payloads omitted.
- Omitting `taxContext.baselineMagi` when a sale produces `capitalGain > 0` (so 3.8% NIIT cannot be determined) or requesting default `rsu_vest` tranche selection when zero tranches vest in `taxYear` returns `ok: true` with `status: "insufficient_input"` and exact RFC 6901 `issues[].pointer` values (`/taxContext/baselineMagi`, `/event`). When `capitalGain <= 0`, `niitTax` is `$0.00` and `baselineMagi` is not required.
- Inspect schemas and client declarations offline with `planfi --json ops schema -compact project-equity-comp`, `planfi ops typescript project-equity-comp`, and `planfi ops python project-equity-comp`.

## Portfolio benchmark

Pass an optional `benchmark` to `ops portfolio-performance` or `Household.PortfolioPerformance`. For a saved account named `brokerage`, with closing statements on both dates, send this document on stdin or as a JSON filename.

```json
{
  "accountIds":["brokerage"], "from":"2025-12-31", "through":"2026-12-31",
  "benchmark":{
    "name":"Household policy index", "source":"Synthetic reinvested-income index",
    "currency":"USD", "basis":"total_return",
    "observations":[{"date":"2025-12-31","level":100},{"date":"2026-12-31","level":99}]
  }
}
```

Each calendar date must be unique and each level positive and finite. Only observations on the two named closes enter the cumulative index return. Pass an empty observation array to report missing dates. A missing endpoint appears in `benchmark.missingDates`; an independently known household return remains available. Missing household capital or statements can leave the benchmark return available with a `householdUnavailable` explanation. In either case a difference requires both returns.

The response echoes source, currency, basis and the two observations used. `benchmark.return` and `household.timeWeightedReturn` are decimal fractions. For `total_return` the difference in **percentage points** is `activeReturnPoints = 100 × (household return − benchmark return)`. Select `price` for levels that exclude distributions; this returns the separately labeled `differenceToPriceIndexPoints`. Benchmark comparisons use household time-weighted return regardless of deposit timing. Annualized personal return remains a separate field. [Runnable example](walkthroughs/portfolio-benchmark.md)

## Lender payments and outstanding principal

Use `save-lender-loan`, `record-loan-payment` and `loan-register` to track principal and interest against an imported bank payment, optionally persisting contractual defaults (`defaultApr`, `defaultMinPayment`, `originalTermMonths`, `monthlyPI`, `pmi`) on the saved loan. Select `loanLiabilities` when forecasting a modeled debt from a dated Budget close. [Loan register and worked example](lender-loans.md)

Mortgage payments can include restricted escrow. Use `record-escrow-disbursement` when the servicer pays a bill from that balance. [Dated escrow and linked net worth](lender-loans.md#when-the-servicer-collects-escrow)

Use `compare-debt-payoff` to compare minimums-only baseline, avalanche, and snowball payoff schedules across saved lender loans at `asOf` (inheriting persisted `defaultApr` / `defaultMinPayment` when omitted, with explicit request values taking precedence) and/or inline loans, with deterministic tie-breakers, per-loan payoff milestones, and explicit `insufficient_payment` / `horizon_exceeded` states. Inline-only calls work without `--db`. [Debt payoff strategy comparison](lender-loans.md#compare-payoff-strategies-across-loans)

Use `compare-debt-vs-invest` to compare paying extra cash toward debt first (after-tax avalanche, then investing the freed monthly budget) against paying contractual minimums and investing extra cash immediately at `expectedAnnualReturnBps` with `capitalGainsTaxRateBps` LTCG tax and optional per-loan `marginalTaxDeductionRateBps` interest deductibility, evaluated in exact integer cents at the baseline debt-free horizon with explicit `exclusions` (`state_tax`, `amt`, `niit`, `short_term_gains`, `annual_dividend_tax_drag`) and honest infeasible-baseline handling. Inline-only calls work without `--db`. [Pay debt vs invest extra cash](lender-loans.md#compare-paying-debt-vs-investing-extra-cash)

`save-reimbursement-claim` and `reimbursement-claims` record and review a payer's share of an observed purchase. A dated `reimbursementClaims` election on `forecast-with-accounts` and `saved-forecast-receipt` values any remaining claim as a noncash asset. [Budget example](budget.md#track-an-expense-someone-else-owes-you) · [Invest selection](invest-brokerage.md#include-outstanding-reimbursement-claims)

## Compare a mortgage refinance

Run `planfi ops sample compare-mortgage-refinance | planfi --json ops compare-mortgage-refinance` for a standalone inline comparison (without opening a household store), or replace `currentBalance` with `loanId` and pass `--db` to read a saved active lender loan's remaining principal through `asOf` in one `View` transaction. In Go, call `planning.CompareMortgageRefinance(ctx, req)` for inline requests or `(*planning.Household).CompareMortgageRefinance(ctx, req)` for either source.

Supply fixed nominal annual note rates in `[0, 1]` on the `0.000001` grid, integer terms `1`–`600`, `horizonMonths` `0`–`600`, `closingCostMode` (`upfront_cash` or `rolled_in`), exact USD `closingCosts`, optional `discountPoints`, optional `cashOutAmount`, optional `appraisedValue`, optional `pmiDropRule` (`manual` or `hpa_78_scheduled`, requiring positive `appraisedValue`), optional `currentMonthlyPI`, optional `annualOpportunityRate` (effective annual discount rate in `[0, 1]` on the `0.000001` grid), optional `federalTax` (`marginalRateBps`, `itemizing`, optional `acquisitionDebtLimit` defaulting to `$750,000.00`, and optional `unamortizedOldPoints` defaulting to `$0.00`), and explicit PMI quotes (`currentPMI`, `newPMI`; under `hpa_78_scheduled`, `newPMI.months` may be omitted and `newPMI` itself may be omitted when opening LTV is `<= 80%`). When `loanId` is supplied, omitted `currentAnnualRate`, `currentRemainingMonths`, `currentMonthlyPI`, and `currentPMI` inherit the saved `LenderLoan`'s `defaultApr`, `originalTermMonths`, `monthlyPI`, and `pmi` defaults (adjusting `originalTermMonths` and `pmi.months` by calendar months elapsed from the loan's opening `date` through `asOf`, returning `invalid_input` at `/currentRemainingMonths` if no term remains and dropping PMI to `$0.00` / `0` months once elapsed months reach `pmi.months`), with explicit request values taking precedence. Results always include `asOf`, `closingCostMode`, `status`, and `recordedPrincipal` (`known` for a saved loan, `unknown` for an inline balance). Non-complete statuses (`no_outstanding_balance`, `unsupported` with sorted `reasons[]`, and `insufficient_input` with `missing[]` for omitted PMI quotes) exit `0` with `ok: true` and withhold comparative savings and derived fields. Complete results report `keep` and `refinance` totals, optional `netCashProceeds` (when `cashOutAmount > 0`, equity-neutral at month 0), optional `newLtvBps` (when `appraisedValue` is supplied), optional `derivedNewPmiMonths` (when `pmiDropRule` is `hpa_78_scheduled`), nullable `cashFlowBreakEvenMonth`, `netWorthBreakEvenMonth`, and `netWorthReversalMonth` (scanning months 1 through full payoff independently of `horizonMonths`), and `atHorizon`, `atOldPayoff`, and `atFullPayoff` snapshots; when `annualOpportunityRate` is supplied, complete results also report nullable `npvBreakEvenMonth` and `npvReversalMonth` plus `npvSavings` on each snapshot, and when `federalTax` is supplied, complete results also report nullable `afterTaxBreakEvenMonth` and `afterTaxReversalMonth` plus `afterTaxNetWorthSavings` on each snapshot. See [Compare a mortgage refinance](lender-loans.md#compare-a-mortgage-refinance) for the worked horizon-reversal, NPV discounting, cash-out, HPA 78% PMI, and federal after-tax MID examples.

## Real estate properties and 2026 tax projection

Use `save-real-estate-property`, `get-real-estate-property`, `list-real-estate-properties`, and `archive-real-estate-property` (under the `loans` domain) to manage revision-checked `primary_residence`, `rental`, and `converted_residence` properties in a household database, optionally linked to an active `LenderLoan` via `lenderLoanId`. Run `project-real-estate` (read-only) to project exact integer-cent 2026 federal tax and net sale proceeds (`rulesVersion: "2026.7"`).

Run the bundled primary-residence sample standalone without opening a household database:

```sh
planfi ops sample project-real-estate | planfi --json ops project-real-estate
```

Or save a rental property linked to a `LenderLoan` and project its sale against the live loan payoff balance as of `saleDate` (zero mutations to the household):

```sh
planfi --db /tmp/re.sqlite --json ops set-opening-cash <<'EOF'
{"date":"2021-03-01","amount":{"currency":"USD","amount":"200000.00"}}
EOF

planfi --db /tmp/re.sqlite --json ops save-lender-loan <<'EOF'
{"id":"maple-mortgage","date":"2021-03-01","principal":{"currency":"USD","amount":"400000.00"}}
EOF

planfi --db /tmp/re.sqlite --json ops save-real-estate-property <<'EOF'
{
  "property": {
    "id": "rental-maple-duplex",
    "name": "Maple Duplex",
    "kind": "rental",
    "owner": "Sam",
    "purchaseDate": "2021-03-01",
    "purchasePrice": {"currency": "USD", "amount": "500000.00"},
    "closingCosts": {"currency": "USD", "amount": "15000.00"},
    "landValue": {"currency": "USD", "amount": "100000.00"},
    "inServiceDate": "2021-03-01",
    "lenderLoanId": "maple-mortgage"
  }
}
EOF

planfi --db /tmp/re.sqlite --json ops project-real-estate <<'EOF'
{
  "propertyId": "rental-maple-duplex",
  "taxContext": {
    "taxYear": 2026,
    "filingStatus": "single",
    "baselineOrdinaryTaxableIncome": {"currency": "USD", "amount": "180000.00"},
    "baselineMagi": {"currency": "USD", "amount": "196100.00"}
  },
  "sale": {
    "saleDate": "2026-06-15",
    "grossSaleProceeds": {"currency": "USD", "amount": "620000.00"},
    "sellingCosts": {"currency": "USD", "amount": "37200.00"}
  }
}
EOF
```

In Go, call `planning.ProjectRealEstate(ctx, req)` for an inline `Property` without `LenderLoanID` (no datastore required), or open a household with `planning.Open` / `planning.WithStore`, call `h.SaveRealEstateProperty(ctx, saveReq)`, and call `h.ProjectRealEstate(ctx, req)` with `PropertyID` set (or an inline `Property` carrying `LenderLoanID` via the Go API). In the CLI, `propertyId` opens the `--db` household via `(*planning.Household).ProjectRealEstate`, while inline `property` calls standalone `planning.ProjectRealEstate` without opening any datastore. Saved-property results match inline results to the cent, adding `propertyRevision` and resolving any linked `LenderLoan` remaining principal as of `saleDate` inside a single read-only `View` transaction.

Supported 2026 property kinds (`property.kind`):
- **`primary_residence` (`IRC §121(a)–(b)`, `IRC §1411`):** Evaluates the 2-of-5-year ownership and primary-residence use test using exact Rev. Rul. 66-5 calendar anniversaries (`$250,000.00` cap for `single` / `head_of_household`, `$500,000.00` for `married_joint`). For the bundled `home-oak-ave` sample (`$450,000.00` basis, `$850,000.00` sale, `$50,000.00` selling costs, `$220,000.00` payoff, `single` at `$150,000.00` ordinary / `$166,100.00` MAGI), `section121Exclusion` is `$250,000.00`, `federalCapitalGainsTax` is `$15,000.00`, `niitTax` is `$2,511.80`, `totalFederalTax` is `$17,511.80`, and `netSaleProceeds` is `$562,488.20` (`$0.00` tax and `$580,000.00` net proceeds for `married_joint`).
- **`rental` (`IRC §168(c)/(d)(2)`, `IRS Pub. 527`, `IRC §1(h)(1)(E)`, `IRC §1250`):** Allocates closing costs pro rata to the building (`buildingPrice / purchasePrice`), computes 27.5-year (`330`-month) residential MACRS mid-month depreciation (`0` months if placed in service and sold in the same calendar year), caps unrecaptured §1250 recapture at `25%` stacked above `baselineOrdinaryTaxableIncome`, stacks remaining capital gain above ordinary + §1250 gain, and computes 3.8% NIIT. With `$50,000.00` of pre-sale principal paid on `maple-mortgage` (`$350,000.00` live payoff on `2026-06-15`), `rental-maple-duplex` produces `63` depreciation months, `$78,654.55` accumulated depreciation, `$19,445.89` recapture tax, `$10,170.00` LTCG tax, `$5,417.07` NIIT (`$35,032.96` total federal tax), and `$197,767.04` net sale proceeds.
- **`converted_residence` (`IRC §121(d)(6)`):** Models primary-residence occupancy followed by residential rental conversion (`inServiceDate >= primaryResidenceEndDate`). Post-conversion depreciation remains non-excludable unrecaptured §1250 gain while remaining appreciation qualifies for the §121 exclusion when the 2-of-5-year test is met (`converted-birch-bungalow`: `30` months, `$29,090.91` unrecaptured §1250 gain, `$170,000.00` §121 exclusion, `$7,054.98` recapture tax, `$957.25` NIIT, `$8,012.23` total federal tax, `$561,987.77` net sale proceeds).

### Explicit real estate exclusions and fail-closed boundaries

Every `project-real-estate` response emits the sorted `exclusions` array:
`capital_loss_deduction_limit`, `commercial_39yr_macrs`, `cost_segregation`, `itemized_deductions`, `passive_loss_469`, `section_1031_exchange`, `section_121_nonqualified_use`, `section_121_partial_exclusion`, and `state_tax`.

- Supplying any excluded code in `requiredTaxTreatments`, passing `taxYear != 2026`, passing `filingStatus: "married_separate"`, or projecting a `converted_residence` with rental `inServiceDate` preceding `primaryResidenceEndDate` (pre-residence nonqualified use under `IRC §121(b)(5)`) returns `ok: true` with `status: "unsupported"`, populated `issues[]`, and `projection` omitted.
- Omitting `taxContext.baselineMagi` when total taxable gain (`unrecaptured1250Gain + taxableCapitalGain`) is positive returns `ok: true` with `status: "insufficient_input"` and `issues[0].pointer = "/taxContext/baselineMagi"`. When total taxable gain is `$0.00` (for example full MFJ §121 exclusion or a loss sale), `niitTax` is `$0.00` and `baselineMagi` is not required.
- Inspect schemas and client declarations offline with `planfi --json ops schema -compact project-real-estate`, `planfi ops typescript project-real-estate`, and `planfi ops python project-real-estate`.
