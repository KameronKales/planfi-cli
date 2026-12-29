# PlanFi Invest: Accounts, Brokerage Lots, Performance and Tax-Loss Harvesting

Back to [PlanFi Invest](invest.md) (`planfi guide invest`).

## Selling tax lots

Run `planfi invest example tax-lots` for a complete sale. Each entry in `lots` describes shares of the same asset, with total `costBasis` in USD and its calendar `acquireDate`. Supply `saleDate` explicitly for reproducible holding periods. An exact one-year anniversary counts as short term. The following day starts long-term treatment. The calculator rejects future acquisitions, invalid calendar dates and sales that exceed the available shares. With `method: "SPECIFIC"`, supply enough shares in `specificLotIds`, in disposal order.

Set `ordinaryTaxableIncome` to ordinary taxable income before the sale. The federal estimate taxes a net short-term gain across the applicable income brackets and stacks a net long-term gain above ordinary income and the net taxable short-term gain. For the net investment income tax, supply post-sale `magi` when available. Otherwise the estimate uses ordinary taxable income plus net taxable gains as a proxy. [IRS Publication 505](https://www.irs.gov/publications/p505)

For wash-sale analysis, list substantially identical replacement shares under `recentPurchases`, with a date, quantity and optional total purchase `costBasis` in USD. Include purchases through 30 days after the sale. The calculator matches purchases in acquisition order. Each `replacementAdjustments` row identifies the purchase index and matched quantity. For a taxable replacement, the disallowed loss increases basis. A purchase cost of $800 plus a $250 disallowed loss produces `adjustedReplacementBasis` of $1,050. [IRS Publication 550](https://www.irs.gov/publications/p550)

Use `recentPurchases[].account` for the same investor's `taxable`, `traditional_ira` or `roth_ira` account. Omitted accounts default to taxable. Selling ten shares at a $10 loss per share and replacing four in taxable and six in an IRA disallows $100. The taxable purchase gets a $40 `basisAdjustment`. The other $60 appears in `permanentlyDisallowedLoss` and leaves IRA basis unchanged. The optional crypto scenario applies the same treatment when the securities-rule assumption is enabled. [IRS Revenue Ruling 2008-5](https://www.irs.gov/pub/irs-drop/rr-08-05.pdf)

## Resell a wash-sale replacement

Supply the acquisition cost for each taxable replacement. Copy its `replacementAdjustments[].replacementLots` into the next sale’s `lots`. Each segment keeps its actual `acquireDate`, its adjusted basis, and any earlier `holdingPeriodStart` used for gain character. Partial purchases can produce several segments. IRA replacements continue to report a permanently disallowed loss. [IRS Publication 550, wash sales](https://www.irs.gov/publications/p550)

## Where are our investment accounts held?

Use `planfi invest accounts list` to see each account's owner, custodian, type, balance and statement date, followed by totals by custodian. Create accounts with names your family recognizes. When two accounts share a name, `show` reports both IDs so you can choose one. The ID stays stable when a display name changes. The inventory is household-wide and available to every scenario.

Start with a fresh database and a development build. These examples use invented accounts.

```sh
export PLANFI_DB=./inventory-example.sqlite
planfi invest accounts example > former.json
planfi invest accounts save former.json
planfi invest accounts add current --name "Current employer plan" --owner Finch --custodian "Cinder Custody" --kind 401k --employer "Birch Studio" --balance 2100.10 --as-of 2026-01-31
planfi invest accounts add river-hsa --name "Health savings" --owner River --custodian "Pine Custody" --kind hsa
planfi invest accounts list
planfi invest accounts list --custodian "Cinder Custody" --owner Finch
planfi invest accounts show "Former employer plan"
```

The former plan's $5,400.07 statement includes two synthetic funds worth $1,400.05 in total. The remaining $4,000.02 is unitemized. The two Cinder accounts hold $7,500.17. River's HSA appears with an unknown balance until a statement is available. Enter `--balance 0 --as-of YYYY-MM-DD` to record an observed zero. A joint account takes repeated `--owner` flags and contributes its balance once. Valid kinds are `401k`, `403b`, `457b`, `traditional-ira`, `roth-ira`, `hsa`, `529`, `brokerage` and `other`. Optional `--opened-on YYYY-MM-DD` (`openedOn`) records the account's statutory opening date, optional `--contribution-basis USD` (`contributionBasis`, requires `--kind 529` and `--as-of`) records the custodian-confirmed cumulative 529 contribution basis for `ops compare-529-funding`, and optional `--beneficiary NAME` (`beneficiary`, requires `--kind 529`) tags a 529 account's beneficiary so `ops compare-529-funding` can detect sibling accounts sharing one `$35,000` lifetime Roth rollover cap.

Holdings are optional USD market values on the account's statement date. A symbol is optional. You can enter a fund, company stock or cash line by name. When holdings exceed the recorded balance, inspect the negative difference and the statement before using the numbers. A household total uses known statement balances and reports how many are missing. Dates can differ between statements.

To change a balance or holdings, export the account, edit its fields and save. Export includes the revision. If another writer saved a newer version, export again and reapply your change.

```sh
planfi invest accounts export finch-former > former-update.json
# Edit account.asOf, account.balance.value.amount and any holdings for that date.
planfi invest accounts save former-update.json
```

### Use recorded balances in a forecast

Create a saved scenario and explicitly select the accounts for this projection. These commands use the same database as above. The example scenario starts with $25,000 in stocks and $5,000 in cash. The two brokerage statements replace its opening stock amount with $700.01. Opening net worth for this projection is $5,700.01.

```sh
planfi invest example plan > inventory-plan.json
{ printf '%s' '{"scenario":"baseline","plan":'; cat inventory-plan.json; printf '}\n'; } | planfi --json ops create-scenario
planfi invest accounts add joint-main --name "Joint brokerage" --owner Finch --owner River --custodian "Cinder Custody" --kind brokerage --balance 550.03 --as-of 2026-01-31
planfi invest accounts add second --name "Second brokerage" --owner Finch --custodian "Pine Custody" --kind brokerage --balance 149.98 --as-of 2026-01-31
printf '%s\n' '{"scenario":"baseline","accountIds":["joint-main","second"],"months":1}' | planfi --json invest accounts forecast -
```

Inspect `result.sources` for each account ID, date, revision, amount and destination field. Each selected statement needs a known balance at the same close as the other accounts and any observed Budget cash. [Capture and replay the combined forecast](operations-brokerage.md#capture-selected-accounts-and-budget-cash-together). Brokerage balances replace the aggregate opening stocks in a scenario without separately tracked stock positions. For a modeled traditional or Roth IRA, the inventory ID, owner and IRA type must match the plan's retirement account. Use the December 31 statement preceding its first projection year. A development build also maps pretax 401(k)s and HSAs to matching accounts in `householdBenefits`. To project the scenario with its saved assumptions, run `ops saved-forecast`. [Operation contracts](operations.md)

## Show a foreign statement in USD

A US household with EUR 100.00 at a custodian and USD 10.00 in a domestic account has USD 120.00 at a rate of 1.10 USD per EUR. A later statement of the same EUR 100.00 at 1.20 brings the total to USD 130.00. Recording the valuation leaves cash flows, dividend income and taxable transaction ledgers unchanged. [Statement input](../examples/native-currency-statement.json) · [Runnable comparison](walkthroughs/native-currency-valuation.md)

```sh
planfi --db household.sqlite invest accounts save examples/native-currency-statement.json
planfi --db household.sqlite invest accounts show euro-reserve
planfi --db household.sqlite invest accounts list --as-of 2026-01-31
planfi --db household.sqlite invest accounts history euro-reserve
```

Use the account's `asOf` for its statement date. Beside `account`, enter `nativeStatement.currency`, the original decimal-string `amount`, and an optional `quote`. Enter the two currencies in the order printed by the custodian. The positive decimal `rate` is the number of `quoteCurrency` units per one `baseCurrency` unit. The pair must contain both USD and the native currency. Include its `date` on or before the statement close and its `source`. An older quote keeps its original date visible. The caller selects any maximum quote age. Start with `account.balance: {"status":"unknown"}` so PlanFi computes the USD amount. If you also supply a known USD balance it must equal the translation. Optional holdings use USD and are already included in the account total.

A nonzero native quantity without a quote has an unknown USD balance. The inventory returns the sum of known accounts in `knownBalanceTotal` and counts unpriced and other unknown accounts in `unknownBalanceCount`. A native zero has a known USD value of zero even without a quote. PlanFi retains the original quantity string, the rate string, and the supplied source and dates. It converts with exact decimal arithmetic and rounds once to the nearest USD cent, rounding a half cent up.

Use `invest accounts export ID` to edit a statement. For a later observation, update the account date, quote date, rate and source, then save the exported request with its revision. An as-of inventory selects the newest retained dated observation through that day for each account. It shows the date actually used and applies any filters to the historical owner, account kind and institution. Undated accounts and accounts first observed later have no dated evidence in that view. A correction entered later for the same statement date wins for that date; history retains each original revision. The USD difference between statements can appear as a valuation gain or loss in performance. This workflow records market values. Use explicit transactions and applicable tax records for exchanges and dispositions.

### When the custodian quotes euros per U.S. dollar

A January quote of 0.80 EUR per USD values EUR 100.00 at $125.00. Enter USD as the base and EUR as the quote currency. PlanFi divides the euro amount by 0.80 and retains the source rate. At 0.90 the same statement units are worth $111.11. With $10 in the domestic account, the $130 reserve target is met in January ($135.00) and missed in February ($121.11).

For an existing household with these observations, run `planfi --json invest accounts list --as-of 2026-01-31`. To reproduce the example from the source checkout, use a fresh database.

```sh
scratch=$(mktemp -d)
planfi --db "$scratch/plan.sqlite" invest accounts save examples/fx-reserve-usd.json
planfi --db "$scratch/plan.sqlite" invest accounts save examples/fx-reserve-jan.json
planfi --db "$scratch/plan.sqlite" invest accounts save examples/fx-reserve-feb.json
planfi --db "$scratch/plan.sqlite" --json invest accounts list --as-of 2026-01-31
planfi --db "$scratch/plan.sqlite" --json invest accounts list --as-of 2026-02-28
```

Inspect `result.knownBalanceTotal` and each account’s saved quote. Both closes report USD and round once to the nearest cent, rounding half a cent up.

## How much of my balance growth came from investing?

Use dated statements for each named account. Save balances with `invest accounts save`, supplying the current revision when editing. Corrections for an earlier date create a new revision and preserve the more recent statement used for forecasting. `invest accounts history ID` includes earlier entries. A history upgraded from older versions starts with the last observation available to PlanFi.

Record each actual cash movement once. Supply `toAccount` for a deposit, `fromAccount` for a withdrawal, and both IDs for a transfer. An identical flow ID and payload can be retried safely. Use statements that include all held investments and retained cash. Reinvested dividends and trades within the account already appear in its closing balance. Record all external movements before measuring performance.

```sh
planfi invest accounts flow deposit.json
planfi invest accounts performance period.json
```

For the period request, supply `{"accountIds":["birch"],"from":"2025-12-31","through":"2026-02-28"}`. An account opens with $1,000, closes January at $1,100, receives $500 on February 1 and closes February at $1,760. Investment gain is $1,760 − $1,000 − $500 = $260. Linking January's 10% and February's 10% gives a cumulative 21%. Moves between selected accounts cancel for the household and remain visible for each account.

The reporting interval begins after the opening statement close and includes the ending close. Deposits and owned-account transfers occur at the opening of their posted date, external withdrawals at close. Exact time-weighted returns require the preceding close for an opening flow and the same-day close for a closing withdrawal, for every account in the selection. The result explains missing valuations or nonpositive invested capital. Dollar gain remains measurable when both endpoint values and flows are known.

### What did my invested dollars earn?

`planfi invest accounts performance` reports `annualizedMoneyWeightedReturn` alongside cumulative `timeWeightedReturn`. With a $1,000 opening balance on December 31, 2025 and $1,500 on June 30, 2026, consider the two December 31, 2026 outcomes below. Both have the same investment performance.

| July 1 deposit | December close | Dollar gain | Cumulative time-weighted | Annualized personal |
| ---: | ---: | ---: | ---: | ---: |
| $9,000 | $8,400 | −$1,600 | +20% | −27.2592% |
| $0 | $1,200 | +$200 | +20% | +20% |

Personal return solves for the annual rate that grows each dated deposit and the opening capital to the closing value plus withdrawals, using actual calendar days divided by 365. The $9,000 was invested for 183 days. Each report describes the selected accounts, with their internal transfers canceling. This measure needs both endpoint valuations and the external cash movements. It can still be available when an intermediate statement required for time-weighted reporting is missing. Use `examples/personal-return-deposit.json` and `examples/personal-return-control.json` with the same saved-account commands above.

See [security contributions](security-contributions.md) to identify the holdings that produced a portfolio's gain.

In Go, read `InvestmentPerformance.AnnualizedMoneyWeightedReturn` as an optional decimal rate. The matching JSON field is `annualizedMoneyWeightedReturn`. `moneyWeightedUnavailable` explains absent capital, no solution, multiple solutions, or a series whose unique rate cannot be certified numerically. A complete unrecovered loss returns −100%. Results round to eight decimal places where representable, retaining the distinction from a complete loss. The solver declines near-tangent solutions and series requiring more than 64 levels of sign-change isolation. [Portfolio Performance money-weighted return methodology](https://help.portfolio-performance.info/en/concepts/performance/money-weighted/)

## Record an executed trade

For a USD taxable brokerage, start execution tracking from a fully itemized, dated statement. Include one settled cash line (`assetClass: "cash"`, even when zero) and each existing equity lot with its stable ID, original acquisition date, remaining shares and cost basis. A cash-only opening works too. Give each settled fill an ID unique within its account. A buy creates a lot with the buy ID; a sell names that lot. Run the complete two-trade example in a temporary household:

```sh
./planfi guide example brokerage-trades
```

Use `invest accounts trade REQUEST.json` or the typed `post-brokerage-trade` operation. Each request pins the latest account revision. An identical trade ID and terms return the original receipt even after later activity. An ID with changed terms or an oversell fails atomically. Enter settled fills in trade-date order. The engine posts cash and shares together on the trade date. Buying ten shares at $50 plus $5 commission uses $505 cash and creates $505 basis. Selling four at $60 less $2 commission returns $238 cash, recognizes $36 gain, and leaves six shares with $303 basis. Sale basis is proportional to that specific lot, rounded to the nearest cent with half cents rounded up. The last disposition consumes the remaining cents.

The execution snapshot marks the traded symbol at its fill price and carries other symbols at their last saved values. Account-backed forecasts label this source `trade-estimate`. Supply a dated observed statement to measure actual performance. Set `reconcileTrades: true` on `save-investment-account` to check cash, lot IDs, symbols, acquisition dates, quantities and basis against the latest execution before recording the observed closing values. In the example the observed account closes at $1,093, with $733 cash and $360 stock. Its $93 investment gain since opening includes market movement and fees. Internal trades generate no deposit or withdrawal. Read `invest accounts history ID` to distinguish execution receipts from statements.

Execution tracking supports whole and fractional US equity shares, USD fills, explicitly identified lots, and nonnegative commissions capped at sale proceeds. Record reinvested dividends with the dividend operation. Short positions, mergers and spinoffs, unsettled cash, foreign currency and tax adjustments including wash sales are outside this model. Existing statement-only accounts and what-if rebalancing continue to accept their original inputs.

## Cash dividends and reinvestments

Run the paired examples in a temporary household:

```sh
./planfi guide example brokerage-dividends
```

Use `invest accounts dividend REQUEST.json`, the typed `post-brokerage-dividend` operation, or Go's `Household.PostBrokerageDividend` to record a positive USD payout for a named security in an itemized taxable brokerage. Enter the payment date, broker activity ID, uppercase equity symbol and amount actually received. The paying security may already have been sold by payment day. An unchanged retry returns its first receipt, even after a later statement. Purchases, sales and dividends share an ID namespace within each account.

Leave `reinvestment` absent to keep the cash. To reinvest, supply shares, execution price and optional commission. The same-day purchase uses up to the payment amount, credits any remainder to cash, and creates a lot with the payment ID and acquisition date. Commission increases that lot's basis. A reinvestment reprices holdings of the same symbol at the fill price. Cash-only payments carry prior security values. Account-backed forecasts identify the resulting value as a `dividend-estimate`. Reconcile the next independently observed statement with `reconcileTrades: true`.

For ten $50 shares and $500 settled cash, a $50 dividend raises cash to $550. Reinvesting it at $50 leaves $500 cash and adds one share with $50 basis. Each account closes at $1,050. Performance between the $1,000 opening and that observed close reports $50 investment gain, $50 recorded dividend income and zero external flow. The income field sums actual receipts in the selected period after the opening date and through the closing date. It can explain part of the gain even if market prices changed.

Classification defaults to `unknown`. Use `ordinary` for a payment confirmed entirely nonqualified and `qualified` for a payment confirmed entirely qualified. Mixed payments can use separate broker line IDs for each confirmed portion. The engine preserves the supplied classification without calculating income tax. Return of capital requires a separate basis adjustment and is rejected. Gross-up for withholding and reinvestment in another security are outside this operation.

## Fractional brokerage lots

A broker can put a $12.50 dividend into a quarter share at $50. Starting with ten shares and $500 cash, the reconciled account has 10.25 shares, $512.50 total basis and $1,012.50 total value. A $25 payout at the same price buys half a share and produces $1,025 total value. Cash remains $500 in both cases. Each payment is earned investment income.

```sh
./planfi guide example fractional-brokerage
```

Use a positive JSON number for `shares` on an opening lot, buy, specific-lot sale or reinvestment. The minimum increment is 0.000001 share. Whole quantities and equivalent decimal spellings replay the same receipt. Gross cash and marked value are the share quantity times the USD price, rounded for each fill or held lot to the nearest cent, with half cents rounded up. Commissions then increase buy basis or reduce sale proceeds. Sold basis is proportional to shares disposed from that specific lot. Selling 0.0625 out of a 0.25-share lot with $12.50 basis assigns $3.13 to the first sale. The remaining 0.1875 shares take the remaining $9.37 upon sale.

The Go types `BrokerageLot`, `BrokerageTrade` and `BrokerageReinvestment` preserve their `Shares int64` field for whole-share callers. Use keyed literals, such as `planning.BrokerageLot{ID: "buy-1", Acquired: "2026-01-05", Shares: 10}`. Existing positional literals for any of these three structs must switch to field names. On a fractional fill, `Shares` is the whole component. Use `Quantity()` for the full amount, and `SetQuantity(planning.WholeShares(n))` to replace a fractional amount with a whole one.

```go
quantity, err := planning.ParseShareQuantity("0.0625")
if err != nil {
    return err
}
trade.SetQuantity(quantity)
fmt.Println(trade.Quantity().String()) // 0.0625
```

## Stock splits in a brokerage account

Run the two statement examples in a temporary household:

```sh
./planfi guide example brokerage-splits
```

Use `invest accounts split REQUEST.json`, `ops post-brokerage-split`, or `Household.PostBrokerageSplit` for a noncash split of the same US equity in a fully itemized taxable account. Enter the issuer's effective date, uppercase symbol, stable activity ID, and positive integer `newShares` and `oldShares`. For a 2-for-1 split enter 2 and 1. For a 1-for-2 reverse split enter 1 and 2. The operation uses the current account revision, and equivalent ratios replay the original receipt. For same-day fills, post in the broker's effective order.

Every open lot of that security changes quantity by the ratio. Each keeps its original acquisition date, lot ID, total basis and last marked total value. The resulting value is a `split-estimate`. Supply a separate observed statement to measure performance and set `reconcileTrades: true` to check cash and lots. A later sale uses the original lot ID and its post-split quantity.

An account with $820 cash and two $40 lots of 3 and 1.5 shares has $120 and $60 basis. A 2-for-1 split yields 6 and 3 shares. A 1-for-2 reverse yields 1.5 and 0.75. At the adjusted price both accounts remain worth $1,000, with zero external flow and zero split gain. In the forward case, selling 1.5 shares of the second lot at $22 realizes $3 on $30 basis.

Each post-split lot must fit the supported precision of one millionth of a share. A ratio that needs rounding is rejected before any lot changes. Enter this action only when the broker retains the exact resulting shares. Cash paid for fractions, taxable distributions, issuer or symbol changes, mergers and spinoffs require different accounting. [IRS Publication 550, Basis of Investment Property](https://www.irs.gov/publications/p550) · [GnuCash stock splits](https://www.gnucash.org/docs/v5/C/gnucash-guide/invest-splitsnmergers1.html#invest-simplesplit)

## Holding periods and the tax on a proposed brokerage sale

A stock purchase starts its US federal holding period the day after the purchase trade date. The sale trade date counts. A sale on the first anniversary is short-term. The following day qualifies for long-term treatment. Use the trade dates on the broker's confirmation. A split carries forward the original lot date. A dividend reinvestment creates a new purchase. These rules cover ordinary purchased stock. Gifted and wash-adjusted lots can have other holding periods. Eligible inherited stock uses the long-term rule below. [IRS Publication 550, Holding Period](https://www.irs.gov/publications/p550#en_US_2025_publink100010543)

Run `./planfi guide example brokerage-holding-period`. It creates two temporary brokerage accounts with $20 settled USD and ten shares bought on March 3, 2025 for $800 total. Selling for $1,000 on March 3, 2026 realizes $200 of short-term gain. On March 4, the same $200 is long-term. With $100,000 in other taxable income for a single filer, the 2026 federal rebalance estimate is $44 on the anniversary or $30 the following day. The illustration excludes state tax, wash sales and offsetting gains or losses. The specific-lot sale records the realized gain separately from the preview's tax estimate.

For tracked lots enter the purchase date once. Saved accounts derive the term as of each statement, even when an older snapshot says short or omits the term. For a wash-sale replacement lot, keep the actual purchase trade date in `lot.acquired`, enter the current adjusted total basis in `costBasis`, and optionally supply `lot.holdingPeriodStart` (`<= acquired`, IRC §1223(3)) and nonnegative `lot.washSaleBasisAdjustment` (IRC §1091(d), which may exceed current `costBasis` after subsequent basis reductions such as nondividend distributions) so `save-investment-account`, `screen-tax-loss-harvesting`, `rebalance-with-accounts`, and `post-brokerage-trade` preserve tacked long-term character while keeping `lot.acquired` for 30-day wash-sale screening. A later statement may supply previously absent `holdingPeriodStart` or `washSaleBasisAdjustment` on an existing lot whose shares, security, actual purchase date, and total basis still match, while established values remain protected against conflicting changes or silent drops. For a statement-only security, enter its broker-reported basis and term. An ordinary USD cash balance needs no holding term. New sale receipts retain the acquisition date, any tacked `holdingPeriodStart`, and holding term after the last share has been sold. Older receipts continue to replay with the fields they originally recorded.

## Sell a taxable stock lot received by inheritance

Use `acquisitionType: "inherited"` on a US-equity lot whose documented basis is determined under IRC section 1014. Enter the actual acquisition date and the total adjusted USD basis of the remaining shares. Estate or broker records often supply the date-of-death fair market value. That can increase or decrease basis. Obtain the applicable figure when an alternate valuation, estate-gift exception or other special basis rule applies. This election records known tax treatment and does not calculate a valuation or change an IRA beneficiary designation.

Ten shares with $1,000 documented basis received February 1 and sold March 1 for $1,100 realize $100 long-term gain. The otherwise identical ordinary purchase realizes $100 short-term gain. At $100,000 of ordinary taxable income for a single filer in 2026, the rebalance estimates are $15 and $22. The actual sale retains acquisition date, basis allocated, realized gain and holding period even after the last share is sold. A same-owner in-kind transfer carries the inherited treatment to both remaining and delivered shares; a split preserves it too. Keep the provenance when reconciling the next statement. Ordinary lots can omit `acquisitionType` or use `"purchase"`. Run `./planfi guide example inherited-stock` to see both outcomes. [IRS Publication 550](https://www.irs.gov/publications/p550) · [IRS Publication 551](https://www.irs.gov/publications/p551#en_US_202512_publink1000257012)

## Actual interest on brokerage cash

Use `invest accounts interest REQUEST.json` or `ops post-brokerage-interest` for ordinary interest the broker has already credited to settled USD cash. Enter the broker's activity ID, credit date, positive amount and the account revision. The account needs a known balance and itemized holdings that add up to it. Identify settled USD with a single cash holding without a security symbol. Other securities can be held at their statement values without entering lot IDs. Record an owner contribution using `save-investment-flow` and its observed statement. For a distribution from a money-market **fund**, check the broker's classification and use the dividend workflow where appropriate. [IRS Publication 550](https://www.irs.gov/publications/p550#en_US_2025_publink10009864)

Run `./planfi guide example brokerage-interest`. Starting with $1,000, $4.17 in credited interest and a $4.17 owner deposit both produce $1,004.17. The interest case shows $4.17 gain and zero external flow. The deposit records $4.17 external flow and zero gain. If the household deposits $20 and also earns $4.17, the statement closes at $1,024.17. These entries use the actual cash credited. APY projections, tax-exempt interest, withholding and margin charges require other inputs or workflows.

Read the original receipt from the account history. Forecast sources label an interest-derived balance `interest-estimate`. Save a separate observed close before measuring return, using `reconcileTrades: true` to compare settled cash and tracked lots to the latest brokerage activity. This leaves the prices of statement-only securities to the statement. Portfolio performance separately reports credited interest and dividends for each account and the selected household between the opening and ending closes.

An explicit cost basis on ordinary USD cash stays at its face value through new interest, trades and dividends. An older execution may have carried the previous cash basis forward unchanged. If the cash value and its explicit basis differ, enter the next independently observed statement with the actual USD balance and either omit its cash basis or enter that same value. Preserve every security line and use a new statement revision. You can then post the next interest credit. Historical receipts keep the originally recorded values. A symbol-bearing money-market security is a separate holding.

## Forecast brokerage cash at its own return

For a saved investment account, `planfi invest accounts forecast REQUEST.json` and `ops forecast-with-accounts` accept a decimal annual cash return alongside the selection.

```json
{
  "scenario": "household",
  "accountIds": ["broker"],
  "months": 24,
  "brokerageAllocation": {"cashAnnualReturn": 0}
}
```

This setting gives settled USD cash its own effective annual return, net of fees. A settled USD line has the cash class, no security symbol or lot, and an absent or par cost basis. Every remaining dollar uses the scenario’s portfolio return and applicable investment fees, including symbol-bearing money-market funds, bonds, unitemized amounts and lines without a class. A balance-only account therefore retains its aggregate portfolio assumption. The sources show `settledCash`, `invested` and the `unclassified` part of invested. Reconcile a statement whose itemized values exceed its reported total before using this policy. Omitting the policy keeps the existing aggregate projection.

Under `rows`, `brokerageCash` is already included in net worth and available inside the taxable portfolio. `cash` still shows the scenario’s own or linked Budget cash. The forecast invests net additions and uses settled cash for net portfolio outflows before selling invested assets. Holdings drift between dates. Set the cash return explicitly and use the account’s same-close statement when linking checking. To capture the calculation, pass the same policy and the preview’s `sourceVersion` as `expectedSourceVersion` to `ops saved-forecast-receipt`.

At 0% brokerage cash and 10% equity growth, $4,000 cash plus $6,000 equity reaches $10,600 in one year and $11,260 in two. A separate $1,700 checking balance brings the first year's household total to $12,300. Run `./planfi guide example brokerage-cash-allocation` to compare an all-cash, mixed, all-stock and balance-only account. For a standalone plan the equivalent `stocks.settledCash` object sets `openingBalance` and `annualReturn`. That opening amount is part of `stocks.initialValue`.

## Move shares between your taxable brokerages

Use `planfi invest accounts transfer REQUEST.json` or `planfi --json ops transfer-brokerage-lot REQUEST.json` when a broker delivers actual shares to another custodian for the same beneficial owners. Enter the two latest account revisions, a stable movement ID and the specific lot leaving the first broker.

```json
{
  "id": "move-four",
  "date": "2026-03-02",
  "fromAccount": "cedar",
  "toAccount": "alder",
  "fromRevision": 1,
  "toRevision": 1,
  "lotId": "original",
  "shares": 4,
  "price": {"currency": "USD", "amount": "50.00"}
}
```

Ten shares originally bought for $300 and worth $500 now become six shares at Cedar with $180 basis and four at Alder with $120 original basis. Both accounts retain the original acquisition date. The receipt’s `movement.destinationLotId` identifies the new lot at Alder, even if Alder already uses the source lot’s identifier. The accounts move together and an identical retry returns both original revisions. The household receives no cash or realized gain. Selling all four for $220 later recognizes a $100 gain, subject to the original holding period.

Provide a known, fully itemized source and destination or an observed empty destination. The transfer-date price marks the source lot, while unrelated securities keep their carrying values. Up to six decimal places of shares are supported. Allocate basis to the nearest cent, leaving residual basis and market value at the source. An unchanged unit price on a later transfer preserves previously apportioned cents. The example assumes the actual delivery of shares, without cash in lieu, fees, gifts, retirement rollovers or ownership changes.

After reconciling both custodians’ closing statements, `ops portfolio-performance` shows one `in-kind` flow for the transfer value. For the $200 move, the accounts record −$200 and +$200, and the household records $0 external flow. `ops investment-valuations` preserves each account’s earlier observations. Run `./planfi guide example brokerage-lot-transfer` for the complete transfer, observed closes and subsequent sale. [Portfolio Performance securities transfer](https://help.portfolio-performance.info/en/reference/transaction/transfer/) · [Broker transfer statements](https://www.law.cornell.edu/cfr/text/26/1.6045A-1)

## Include outstanding reimbursement claims

For a saved scenario, pass `"reimbursementClaims":{"date":"2026-02-28","claimIds":["trip"]}` to `ops forecast-with-accounts` or `ops saved-forecast-receipt`. Select the same close as linked Budget cash and any other accounts. The selected balances replace the plan's opening `reimbursementReceivable`. A standalone plan can supply that positive or zero USD amount directly. The projection holds it at face value until the user selects a new close. It contributes to total net worth. Cash, liquid net worth and retirement spending use the actual available assets. Thus $850 checking and $90 outstanding start at $940 total and $850 liquid, with zero growth assumed on the receivable. Use the claim register to inspect repayments/write-offs. New selections reflect actual changes. The source version binds the accepted claim and reviewed bank evidence, and saved receipts replay their original amounts.

[Run the two settlement cases](walkthroughs/reimbursement-claims.md)

A saved scenario can use [reconciled credit-card liabilities](card-register.md) with Budget cash for its opening net worth. Select each card explicitly using the matching statement date.

## Did the household beat its benchmark?

Add a named USD benchmark to `ops portfolio-performance` or `Household.PortfolioPerformance`. Supply the source, return basis and index levels at the exact opening and ending statement closes. This compares the household’s **cumulative time-weighted return** with the index over the same dates. Select a benchmark aligned with the assets, currency and investment policy under review. The caller supplies the observations and their treatment of reinvested income.

With ten shares bought at 15, a fee of 3 and a closing price of 15.05, the household’s return is −1.634%. The reference price moved from 15.21 to 15.05 (−1.052%). The portfolio lagged the price series by 0.582 percentage points. A zero fee changes the difference to +1.385 points. A price series omits dividends and interest, so use the labeled price comparison as context. A reinvested total-return series can support active return. Run `./planfi guide example portfolio-benchmark` to reproduce the two fee elections and an independently derived deposit-timing control. [Request fields](operations-brokerage.md#portfolio-benchmark) · [Portfolio Performance worked prices](https://help.portfolio-performance.info/en/how-to/benchmarking/)

## Screen saved taxable lots for unrealized losses and recent purchases

Run `planfi --json --db HOUSEHOLD ops screen-tax-loss-harvesting` with `{"asOf":"2026-12-01"}` (or `Household.ScreenTaxLossHarvesting` in Go) to review open tracked US-equity lots across active taxable brokerages without writing to storage. Each candidate models an independent hypothetical full sale of one lot with zero sale fees, valued at the normalized symbol's saved quote whose UTC date equals `asOf`. Shares multiply by the full decimal unit price and round once per lot to the nearest cent (half cents up) before subtracting recorded basis. Holding character follows the calendar-year-plus-one-day rule and the existing eligible inherited section 1014 convention (`long` immediately).

For each losing lot, the screen inspects matching purchases in the inclusive 30-day lookback window `[asOf - 30 days, asOf]` across saved household accounts (retained buy and DRIP receipts from sold lots or later-archived accounts, ordinary open lots, and dated statement-only purchase dates) and optional caller-supplied `externalPurchases` (`source: "external"` for unmodeled spouse or outside-custodian accounts). Pass optional disjoint `equivalentSymbolGroups` (such as `[["VTI", "VTSAX"]]`) to flag cross-ticker substantially identical purchases (echoing the conflicting ticker in `conflicts[].symbol`) without hardcoding a built-in IRS ticker table. Sells, interest, cash-only dividends, inheritance, splits and in-kind transfers do not create purchases. A lot's own acquisition (including a fully transferred lot traced through its transfer origin ID) is excluded as self, while distinct same-day buys remain flagged; partial transfers and ambiguous same-day date-only statements emit `ambiguous_acquisition` under `purchases`. For unambiguously same single-owner accounts (case-insensitive), taxable brokerage purchases carry `taxable_deferral` and traditional or Roth IRA acquisitions carry `ira_permanent_disallowance`; other account kinds, different/spouse or joint owners, and ambiguous evidence carry `review_required`.

An empty `conflicts` array never certifies tax clearance: omitting both optional fields returns `purchaseCoverage: "saved_same_symbol_only"` (byte-identical to v1), while supplying `externalPurchases` and/or `equivalentSymbolGroups` reports `"saved_and_external_same_symbol"`, `"saved_with_equivalent_groups"`, or `"saved_and_external_with_equivalent_groups"` — unlisted outside accounts, missing date lists, options, ungrouped substantially identical tickers and future purchases through `forwardWindowThrough` remain uncertified. Always check `valuationStatus` before displaying `grossLoss`. Run `./planfi guide example tax-loss-harvesting-screen` for a temporary-household walkthrough. [26 USC §1091](https://uscode.house.gov/us/usc/119-118/t26/s1091/) · [IRS Rev. Rul. 2008-5](https://www.irs.gov/pub/irs-drop/rr-08-05.pdf) · [26 USC §1223(9)](https://uscode.house.gov/us/usc/119-118/t26/s1223/) · [IRS Pub. 550](https://www.irs.gov/publications/p550)
