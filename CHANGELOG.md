# PlanFi CLI

## 0.1.0-rc.28

### Minor Changes

- 0969677: Discover operations by domain or keyword in a sorted catalog and grouped CLI help.
- d474aa5: Discover a schema-validated synthetic request for each operation and pipe it from the CLI.
- 5e3ad8f: Resolve compact result references offline with a standalone result schema.
- 365384e: **Breaking:** `ops save-quotes` and `Household.SaveQuotes` now return the normalized committed `QuoteObservation` items instead of an empty `{}` / error-only result.

  Calculation impact: Saving quotes returns normalized observation metadata (`symbol`, subcent `price`, UTC `asOf`, `source`). Quote validation, storage, and holding valuations are unchanged: a saved `$42.125` price still values two shares at `$84.25`.

### Patch Changes

- e1b939d: Navigate the CLI operation reference and Go package documentation by financial domain.

  Calculation impact: The package documentation and reference tables leave forecast values unchanged. All 13 monthly-saving rows match rc.27, including the $36,187.26 month-12 net worth.

## 0.1.0-rc.27

### Minor Changes

- 7244d11: Inspect operation envelopes with `ops schema -compact NAME` and cache the canonical Invest Plan with `ops schema plan`. The existing default schema stays self-contained.
- feb918d: Delete scheduled entries, reconcile Budget months, and save or list dated security quotes through Go or JSON operations.

  Calculation impact: The typed operations use the existing Budget and Invest calculations. A confirmed $0.00 replaces a projected $10.07 close, and a saved price of $42.125 values two shares at $84.25. Existing households require no migration.

- 55bdec3: **Breaking for Go callers.** Both Household scenario constructors return `(planning.ScenarioInfo, error)`. Capture the committed revision for the next edit, or discard the first result if you only need the error. The CLI continues to return the scenario ID and revision.

  Calculation impact: Scenario creation and price validation report metadata. Forecast inputs, arithmetic and results are unchanged.

### Patch Changes

- 991f06d: Start with the planning package overview and runnable forecasts and household examples. The installation and integration guides specify the minimum Go toolchain, 1.26.5.

  Calculation impact: The executable examples exercise existing behavior. A $100 stock balance plus a $10.07 contribution closes at $110.07 at zero growth, and a recorded zero cash balance returns a known $0.00.

- db12cf7: Look up request fields, Go calls and results for every operation in the offline reference. Use the new upgrading guide for RC10 opening balances and RC13 forecast inputs.

## 0.1.0-rc.26

### Minor Changes

- bf6dd65: Correct the transfer dates and remaining annual and lifetime room in the 529-to-Roth projection, including a same-beneficiary prior rollover and contribution history.

  Calculation impact: A $12,000 529 opened July 1, 2011 shows $0 for a June 30, 2026 transfer rather than $7,500. On July 1 the same young beneficiary can transfer $7,500, or only $500 if $34,500 was already transferred under the lifetime cap. The first projected year represents the proposed date. Waiting years reduce the projected Roth growth period.

- 3c8f8fd: Account for later same-year Roth conversions when forecasting an owner's earlier nonqualified distributions.

  Calculation impact: A $100 January draw at age 50 and $40 actually converted in December gives $40 of recapture principal, $60 of taxable earnings and $10 of additional tax in January. The receiving Roth gets $40 in December and the conversion is counted as income once.

- 59d0816: Support a real return assumption for historical cash reserves

  Calculation impact: Only the cash portion earns the supplied yield and the default is zero.

- e006248: Preview and confirm bank-supplied replacements and deletions of ordinary posted transactions. Keep the original statement receipt and show the effect of a later correction on its closed balance.

  Calculation impact: replacing a $75.50 debit with $70.50 increases effective Budget and linked Invest cash by $5.00. Deleting the replacement increases cash by a further $70.50. Each change affects cash once.

- 6eb8076: Preview and import explicitly mapped USD bank CSV exports through the same checking and savings ledger as OFX. Each preview identifies the CSV source line and stable bank reference. Ambiguous mappings and invalid rows reject the whole statement.

  Calculation impact: starting at $1,000, a $200 deposit and $75.50 purchase close at $1,124.50. An overlapping export containing the purchase and a $10 refund closes at $1,134.50. Replaying it or importing the equivalent OFX posting preserves cash and the bank reconciliation.

- 5ffd1e7: Compare an owned account with its dated statement and preserve its cleared postings at a zero difference.

  Calculation impact: $1,000 plus $200 less $75.50 gives $1,124.50. Against a $1,134.50 bank close the variance is positive $10. Finishing reconciliation changes neither Budget cash nor linked Invest cash.

- 8013e33: Refresh a cached account register with current corrected bank postings, statement selection dates and removed original FITIDs.

  Calculation impact: Replaying register changes preserves the amounts and allocations returned by a full refresh. A confirmed correction from -$75.50 to -$70.50 replaces the original row; a confirmed deletion removes it.

- a5711a5: Preview and import posted OFX/QFX deposit transactions into household cash. Repeated imports recognize the original bank IDs, and an exact scheduled bill match counts once.

  Calculation impact: A $1,000 opening balance with a $200 deposit and $75.50 debit closes at $1,124.50 for Budget and linked Invest plans.

- 0f67e89: Forecast a quoted monthly borrower-paid private mortgage insurance premium on a covered US fixed-rate loan at origination. Monthly results show principal and interest, extra principal, insurance funding, unpaid amounts and cancellation status.

  Calculation impact: A current $81,000 loan at 6% over ten years with an $81 premium uses $980.27 on its first installment, leaving $9,019.73 of $10,000. The original schedule reaches 78% of the $100,000 original value at payment six. Paying $500 extra moves 80% request eligibility from payment three to payment two. Ending billing earlier requires confirmed cancellation. Plans without an election retain the existing payment.

- 0fbb813: Use a separate return for settled brokerage cash in account-backed forecasts, with source allocations and portable receipts.

  Calculation impact: At 0% cash return and 10% equity growth, a $10,000 brokerage account with $4,000 in cash and $6,000 in stocks ends year one at $10,600 and year two at $11,260 under the selected policy. The separate checking balance remains available in Budget.

- afbd092: Record a brokerage dividend paid in cash or reinvested in a new purchase lot.

  Calculation impact: a $50 dividend on ten $50 shares earns $50 in either case. Reinvestment buys one share with $50 basis, while keeping the payment in cash adds $50 to settled cash. Recorded dividend income is included once in statement-based investment gain and creates no external cash flow.

- e872c56: Optionally name the checking or savings account funding a taxable brokerage transfer and ask for the first date a target transfer is affordable.

  Calculation impact: With $2,500 in household cash, a $1,100 rent bill, a $1,000 household reserve and a 50% share, the household can set aside $200. If $600 reaches checking January 4, the household can transfer $200 on January 1 while preserving checking's $100 floor through January 31. If that $600 arrives January 7, today's source-limited proposal is $0 and January 7 is the first feasible date. Existing household-only requests keep the $200 result.

- c7e587d: Record forward and reverse splits of the same brokerage security, reconcile its lots and retain their acquisition dates and cost basis.

  Calculation impact: a 2-for-1 split converts lots of 3 and 1.5 shares into 6 and 3 while preserving their $120 and $60 basis. A subsequent sale of 1.5 shares from the second lot at $22 realizes $3. A split itself generates zero cash, income and external flow.

- 8e5c79e: Record ordinary interest already credited to brokerage cash and distinguish it from owner contributions and fund dividends.

  Calculation impact: recording $4.17 credited interest on $1,000 now reconciles $1,004.17 of cash with $4.17 of investment gain and zero external flow. Entering $4.17 as an owner deposit instead leaves zero investment gain. Statements and previously recorded activity retain their original amounts and classifications.

- ad5a6da: Export public calculator input paths for app integration

  Calculation impact: Go applications and CLI clients can discover specialist inputs and examples from a shared catalog.

- 977f8de: Import USD credit-card statements, attribute purchases and merchant refunds, and reconcile both sides of a checking payment by their bank identifiers. Apply a reconciled card liability alongside dated Budget cash in a saved Invest forecast and its frozen receipt.

  Calculation impact: a $120 card purchase and $20 refund produce $100 net spending. Paying $80 from $1,000 in checking leaves $920 cash and $20 owed. Reducing the payment to $60 leaves $940 cash and $40 owed. Both close with $900 net assets.

- 729e065: Schedule weekly, quarterly and annual direct cash income and expenses through Budget and the Go and JSON planning interfaces.

  Calculation impact: A quarterly $15 bill beginning January 31 posts on January 31, April 30, July 31 and October 31 in its first year. Selecting an added frequency replaces the need for individual one-off entries. Remove manual duplicates when adopting the schedule.

- 48db286: Assign household cash to spending purposes, carry balances across months and move available funds between categories.

  Calculation impact: With $1,000 cash, $300 reserved for repairs and $200 for food, a $150 grocery purchase leaves $850 cash, $500 unassigned, $300 for repairs and $50 for food.

- f5f1da5: Estimate FDIC-covered and uncovered CD principal

  Calculation impact: Cash ladders aggregate rungs and other same-category bank balances against a cited limit.

- 2942fec: Validate a deposit CSV's running bank balance against its supplied opening and each signed posting before preview or import.

  Calculation impact: Starting at $100, a $5.05 debit and $3.01 debit imply $91.94. A bank line reporting $91.95 now prevents the checked import even if a later amount restores the expected final $92.95.

- 49c205f: Suggest registered commands and recover from operation/calculator mixups

  Calculation impact: Command discovery and error messages only. Financial calculations are unchanged.

- 83929d3: Discover command and operation help without opening a household

  Calculation impact: CLI help and onboarding only. Financial results are unchanged.

- d77b91c: Use a dated foreign investment statement with a custodian rate quoted in either direction against USD.

  Calculation impact: EUR 100.00 at 0.80 EUR per USD values at USD 125.00. Changing the rate to 0.90 values it at USD 111.11. PlanFi divides exactly before rounding at cents and retains the original rate with the observation.

- 6d9b40d: Report capacity for a one-time cash expense and the first limiting date in supplied, saved and per-account cash calendars.

  Calculation impact: A $1,000 balance with a $700.07 bill tomorrow and a $200 reserve supports $99.93 of extra spending today. The added result uses the remaining daily closes through the requested horizon and requires complete coverage.

- 9231c38: Quote a monthly funding schedule for a dated Budget envelope using the household's recorded cash and existing assignments.

  Calculation impact: A roof with $200 reserved toward $1,000 due before July 1 needs $266.67 in April. If other commitments leave $175 for the roof, the April installment is $91.67 short.

- f880ba3: Measure actual investment gains and cumulative time-weighted returns from saved statement revisions and recorded cash flows. Account history preserves corrections and a household view cancels transfers between selected accounts.

  Calculation impact: $1,000 growing to $1,100, a $500 opening deposit, and a $1,760 final statement imply $260 of gain and a 21% cumulative return. Missing boundary valuations leave the return unavailable. Existing households retain their latest saved statement.

- 5434e7d: Set filing status and other ordinary income for individual traditional-account distribution years in CLI and Go forecasts.

  Calculation impact: In the household RMD example, overriding 2027 other ordinary income from $55,000 to $0 reduces the federal estimate on the $10,000 distribution from $1,200 to $0. The optional annualTaxAssumptions array uses the existing tax rule edition. Existing plans use the same household defaults.

- a1a8943: Use remaining regular Roth IRA contributions to fund early retirement spending across an owner's named accounts.

  Calculation impact: In a $12,500 Roth IRA with $10,000 of contribution basis, an elected $10,000 draw at age 50 funds $10,000 of spending with zero federal tax. A gross draw of $11,000 exposes $1,000 of earnings and usually incurs $100 additional tax before age 59½.

- 53537d7: Refresh household exchange rates from the European Central Bank, or import a saved reference-rate XML publication offline. Stored rates retain their EUR base, original decimal precision and publication date.

  Calculation impact: USD 120 at 1.20 USD per EUR and 0.80 GBP per EUR converts to GBP 80.00. A subsequent 0.75 GBP per EUR changes the valuation to GBP 75.00.

- 84bac50: Estimate EE bond accrual and early redemption separately.

  Calculation impact: For an electronic fixed-rate Series EE bond issued since May 2005, enter its issue rate. Interest compounds semiannually. Redemption before five years forfeits the last three months. Treasury guarantees doubling at 20 years and interest stops at 30. An optional extension rate can model a change after original maturity. At a 2% issue rate, the $12.50 base unit reaches $12.76 after one year and $12.69 after the redemption penalty. A $1,000 purchase therefore accrues to $1,020.80 and can be redeemed for $1,015.20.

  **Breaking**. Before this change a one-year $1,000 purchase reported $1,035.26 even without a rate. Supply eeFixedRate or display minimumAtHold when valueAtHold is null.

- 66db25f: Evaluate federal estimated-tax coverage at each installment deadline.

  Calculation impact: An $8,000 aggregate payment previously cleared a possible penalty without payment dates. Check annualCovered for the yearly total and timeliness for the schedule. Supply dated payments for a determined result.

- 0fca8b0: Require known prior-year data for estimated-tax safe harbors.

  Calculation impact: The bundled example previously returned $0 when prior-year tax was omitted. It now uses the $19,746 current-year target. Supply the filing confirmation, tax and AGI to elect the prior-year comparison.

- a1f7fa1: Assess the dollar severity of missed retirement spending across a caller's equally weighted real-return paths, using the same withdrawal math as the historical backtest.

  Calculation impact: Starting with $200 and paying $90 after each of two monthly returns, the loss/gain and gain/loss paths fund half the cases and leave at most $2.50 unpaid. Including loss/loss and gain/gain still funds half the cases, but the worst shortfall becomes $34 and the all-path average becomes $9.13.

- ac8ca51: Identify an unreachable debt payoff.

  Calculation impact: When every supplied payoff option is unreachable, the recommendation has option `none` and a null total cost. A $12 payment on $1,200 at 12% APR covers the monthly interest. After one interest-free payment on a transfer, 24% APR charges $23.76 on the remaining $1,188.

  **Breaking**. A consumer that always indexed a recommended lender should handle option "none" and total cost null before displaying a payoff.

- 219ed71: Add an optional first-year RMD deferral to household IRA forecasts in the CLI and Go library. Inspect each elected account’s statutory deadline, credited withdrawals and remaining obligation.

  Calculation impact: For a first-year owner with $265,000 and zero return, the default pays $10,000 in January of each of the first two years. Electing deferral pays $0 in the first year and $20,392.16 the following April. Existing plans retain their January schedule.

- 00c804a: Project an early retirement award’s increase at full retirement age for months with full or partial Social Security work deductions.

  Calculation impact: a $1,800 PIA reduced for 34 months gives a $1,460 original award. With one full month and one $1 partial deduction, two credits raise the ongoing benefit to $1,480 from the FRA month. A single credited month gives $1,470.

- 9e06173: Record brokerage buys, sales and reinvestment lots with up to six decimal places of shares. Existing whole-share JSON and keyed Go inputs retain their prior meaning.

  **Breaking for Go callers using positional struct literals:** switch `BrokerageLot`, `BrokerageTrade` and `BrokerageReinvestment` literals to keyed fields before upgrading. See the fractional brokerage lot example in the Invest guide.

  Calculation impact: a $12.50 dividend reinvested at $50 buys exactly 0.25 share and adds $12.50 basis without an external deposit. Selling 0.0625 of the lot allocates $3.13 basis. Selling the remaining 0.1875 allocates $9.37.

- 46ab8b8: Fund an ordinary income stream and its federal tax in monthly CLI and Go household forecasts. Specify gross or net income, annual withholding and, optionally, tax-year overrides. Replay includes the same cash, liabilities and payments.

  Calculation impact: Existing plans retain their tax-bracket-only assumption. With the election, a single age-65 filer starting with $10,000 cash, $55,000 income and matching spending pays $3,454 baseline tax. A $10,000 Roth conversion adds $1,200, leaving $5,346 cash. Start with the actual opening balance and remove any separate posting for the same income or tax.

- 19573f1: Show peak-to-trough market losses in retirement backtests

  Calculation impact: A new fractional measure tracks net portfolio drawdown independently of scheduled withdrawals.

- 9f9a270: Show the dollar size of an unfunded retirement withdrawal

  Calculation impact: Failed scenarios distinguish partial withdrawals and cumulative unpaid spending.

- 8c16cd9: Compare retirement spending and dated benefits across historical monthly market windows using the optional household history mode.

  Calculation impact: A retiree with $18,000, $1,000 monthly spending and Social Security covering expenses after the first year ends all 13 flat-market windows with $6,000. Omitting the benefit leaves $18,000 unpaid per window. The existing constant-withdrawal result remains available alongside the household result.

- a9bc439: Elect 2026 federal Marketplace coverage in household forecasts. Monthly premiums, modeled year-end credit, and unpaid amounts reconcile to household cash and liabilities.

  Calculation impact: in the included single-filer example a $1 taxable Roth conversion raises MAGI above $62,600, eliminates an $8,420.64 credit, and adds $0.12 of federal tax. Year-end cash moves from $88,433.04 to $80,012.28.

- e82e1dd: Schedule a 2026 qualified charitable payment from a named traditional IRA and follow the dollars through required distributions, cash, federal tax and Medicare income.

  Calculation impact: an eligible $4,000 direct payment against a $10,000 RMD leaves $6,000 for the household. In the included single-filer example, 2026 federal income tax falls from $4,654 to $4,174 and December cash changes from $15,346 to $11,826. Read each payment's satisfied RMD, additional giving and any unfunded amount.

- aa06008: Report the household’s native cash, investment balances and category budgets in its chosen currency using dated exchange-rate evidence.

  Calculation impact: EUR 80 cash and USD 120 in investments are worth GBP 162 at a close of GBP 0.90 and USD 1.20 per EUR. An earlier EUR 20 expense at GBP 0.80 per EUR remains GBP 16. An absent rate leaves the affected amount unknown.

- 73c3694: Move whole or fractional shares between same-owner taxable brokerages while preserving acquisition date, basis and account-level performance.

  Calculation impact: Moving four of ten shares worth $500 with $300 original basis carries $120 basis and $200 market value. The household has no external flow or taxable sale. Selling the four later for $220 realizes $100 of gain.

- a767644: Record eligible inherited stock with its real acquisition date and long-term holding period.

  Calculation impact: Ten inherited shares with $1,000 documented basis sold for $1,100 one month later realize $100 long-term gain. A single filer with $100,000 in ordinary taxable income sees a $15 federal rebalance estimate, compared with $22 for an ordinary purchase on the same date.

- 7ac90ee: Forecast a dated transfer of an inherited workplace Roth interest and use an administrator-supplied distribution schedule for a successor or trust.

  Calculation impact: Previously an inherited Roth account had to be present at the first January close. A $10,000 inherited interest with $8,000 remaining basis received in June now contributes $0 to the recipient’s opening balance and adds $10,000 of assets in June. Receiving the asset creates no cash or ordinary income. A subsequent $1,000 nonqualified death distribution recognizes $200 of earnings and $24 of ordinary federal tax at a 12% marginal rate, with $0 additional tax. Existing opening-balance accounts keep their current treatment.

- 3949d1f: Project which monthly retirement checks are payable under the 2026 initial Social Security grace-year earnings test.

  Calculation impact: in SSA’s June retirement example with a $1,200 monthly award, the worker receives $3,600 during July through September despite a $7,760 annual assessment. Substantial work in October through December leads to $3,600 actually withheld. The forecast uses the benefits paid to estimate household cash and taxable benefits.

- cbc1c38: Set an effective annual brokerage fee with the optional `stocks.annualFee` in a plan or `planning.Stocks.AnnualFee` in Go.

  Calculation impact: On $10,000 at a flat gross return, a 1% annual fee closes year one at $9,900 instead of $10,000. Omitted and zero fees preserve prior results. Supply a gross return when entering a fee separately.

- 8159a38: Find specialist calculators by name or input with `invest calculators -search TEXT`. Each match includes a runnable example.

  Calculation impact: Search reads the existing input schemas and runs examples through the existing calculator commands.

- 3d55def: Quote a share of investable household cash for one named brokerage, after protecting scheduled payments, category balances, card payment reserves and an additional unassigned cash floor.

  Calculation impact: A $2,500 opening balance, a $1,100 bill and a $1,000 floor leave $400 of surplus. A 50 percent share quotes $200, or $100 when a distinct $200 roof reserve is also protected. The operation leaves the bank and investment ledgers unchanged.

- 8164625: Record household investment accounts by owner, custodian and employer, with optional itemized statement holdings. Inspect known balances, dates, missing observations and differences from holdings through Invest or the Go API.

  Calculation impact: Explicitly selecting compatible accounts supplies opening balances to a forecast. For example, selecting $550.03 and $149.98 in brokerage accounts supplies $700.01 in opening stocks.

- 53ee3b5: Plan savings goals in today's purchasing power

  Calculation impact: Optional inflation translates a current-dollar goal into the nominal target due at the horizon.

- dad68ae: Schedule one-time deposits in investment savings goals

  Calculation impact: The solver credits dated additional deposits at the end of their specified month.

- 427a82d: Find the minimum monthly deposit for a target balance with `ops investment-target` or `planning.InvestmentTarget`.

  Calculation impact: This new standalone operation reports $333.34 per month and a $2,000.02 closing balance for a $1,000 opening balance, $2,000 goal and three months at zero return. Existing forecast results are unaffected by the new operation.

- 6a41335: Separate prior-year IRA basis from taxable withdrawals.

  Calculation impact: In the development household forecast, identify every owner and enter each owner’s complete prior-year nondeductible basis once across all their traditional, SEP and SIMPLE IRA balances. Enter zero explicitly for a fully pretax owner. The fraction uses modeled December balances and distributions, even for a shorter report. Results are projections. Current-year nondeductible contributions, unlisted IRAs, outstanding rollovers, charitable and HSA transfers require separate treatment. A $10,000 withdrawal and $255,000 December balance recover $2,000 of $53,000 opening basis. Federal tax falls from $1,200 to $960 and $51,000 of basis carries forward.

- 9ba2578: Distinguish permanently disallowed IRA replacement losses

  Calculation impact: IRA repurchases can disallow losses without increasing replacement basis. Taxable remains the default replacement account.

- 0642d5c: Import credit-card issuer CSV statements with an explicit account type.

  Calculation impact: A $120 charge leaves $1,000 in checking until a payment posts. A $20 merchant refund and an $80 payment leave $920 checking and $20 owed. Reconcile against the issuer’s signed closing balance and use the reconciled liability in a linked forecast.

- 1906b29: Import posted issuer interest, fees and service charges from USD credit-card OFX/QFX statements.

  Calculation impact: $18.09 of posted financing costs increases card debt by $18.09 without reducing checking before settlement. With $120 of purchases, a $20 refund and an $80 payment, checking closes at $920 and the card owes $38.09.

- 32e3923: Track reviewed lender principal and interest on an existing bank debit and use the remaining principal in a linked household forecast.

  Calculation impact: A $110 debit with $100 principal and $10 interest leaves $1,890 of initial $2,000 cash and $900 of initial $1,000 debt. An extra $50 principal produces $1,840 cash and $850 debt. Cash less debt equals $990 in both cases. Existing payments acquire these effects only after explicit review.

- be9744c: Select recurring Budget entries for dated retirement spending on a saved Invest plan. Forecast previews identify each bill and occurrence, and receipts freeze the reviewed schedule for offline replay.

  Calculation impact: A household electing three $100 monthly bills spends $300 from its $12,000 opening balance. Editing the live Budget bill to $150 changes that forecast's April close from $11,700 to $11,550. Existing scenarios need no migration.

- 6f86e11: Check the 2026 federal Marketplace credit before retirement.

  Calculation impact: The 2026 edition uses the 2025 regional poverty guideline and the enacted federal contribution table. The example assumes full-year eligibility and enrollment in the modeled benchmark silver plan. State subsidies, Medicaid and special eligibility exceptions are excluded. Later projection rows hold this rule edition fixed. Set assumeSubsidyExtension to true only for the hypothetical enhanced schedule. For a single Californian aged 60, $62,600 equals four times $15,650. The annual benchmark premium is $14,655.60 and the contribution is $62,600 × 9.96% = $6,234.96. The federal credit is $8,420.64; another dollar of income eliminates it.

  **Breaking**. Previous defaults granted $9,130.60 at $65,000 in the example. Set the extension explicitly to replay that policy assumption.

- 4284336: Project monthly Medicare Part B and Part D income-related adjustments for individual household members using the filing unit’s income two years earlier. The forecast charges cash once and carries unpaid premiums in household debt.

  Calculation impact: $109,001 of single-filer 2024 MAGI produces $1,148.40 of 2026 adjustments for one member enrolled in both parts all year. A modeled Roth conversion affects premiums two years later under an explicit frozen-table election. Existing forecasts can opt in with householdRmd.medicareSurcharges.

- dc4fe96: Save a spending target for a category and calendar month. Compare posted net purchases with the target and see the separately funded envelope balance.

  Calculation impact: A $400 target with $410 in purchases and $20 in refunds gives $10 of remaining room. If $325 was funded, the same purchases leave a $65 envelope deficit.

- 8d63d50: Track mortgage escrow contributions in observed bank debits and record the bills a servicer pays from that restricted balance.

  Calculation impact: A $140 debit with $100 principal, $10 interest and $30 escrow reduces $2,000 checking to $1,860 and $1,000 debt to $900. After a $25 tax disbursement escrow falls to $5 and the household has $965 in net assets. The linked forecast includes the reserve in net worth while excluding it from spendable cash.

- 73a4c27: Fund retirement spending shortfalls from a named list of qualified Roth and fully pretax traditional IRAs. See each source's gross distribution, federal tax and spending cash in CLI, Go and saved household forecasts.

  Calculation impact: With $1,000 monthly spending and no available income or cash, Roth-first draws exhaust $2,500 in three months and leave $9,500 traditional. Traditional-first leaves $7,000 traditional and the full $2,500 Roth. Existing scenarios retain scheduled draw behavior.

- da243c5: Retain native-currency investment statements, their dated USD conversion evidence and historical account totals.

  Calculation impact: EUR 100.00 and domestic USD 10.00 total USD 120.00 at 1.10 USD per EUR and USD 130.00 at 1.20. The earlier statement keeps its rate and balance. EUR 0.01 at 1.50 rounds to USD 0.02. Unpriced nonzero native quantities remain unknown, and ordinary USD statement results are unchanged.

- 612b982: Move recurring weekend bills or paydays to Monday by setting nextWeekday. If two paydays settle together, each bank deposit clears one scheduled occurrence.

  Calculation impact: With $1,000 in checking and a $250.75 monthly bill anchored January 31, 2026, the Monday election holds January closing cash at $1,000 and moves the first $800 reserve breach to February 2. Without a weekend adjustment January closes at $749.25.

- 24bf5ab: Forecast operating accounts separately through the Go library or the project-account-cash JSON operation.

  Calculation impact: The optional forecast reveals a $500.07 checking overdraft after an $800.07 rent payment when household cash is still $1,499.93. A same-day $600 transfer covers the payment and preserves total household cash. Existing cash calendars keep their inputs and results.

- 024076a: Generate TypeScript request, result and JSON response declarations for a named operation with `planfi ops typescript NAME`.
- 185eef2: Reconcile both bank observations for an explicitly confirmed transfer between household deposit accounts. Each leg remains separately visible while awaiting its counterpart.

  Calculation impact: A $300 transfer from $1,000 checking to $250 savings gives observed closes of $700 and $550, with $1,250 aggregate cash and zero income or spending.

- 377b5b0: Assign guaranteed pension or annuity income to a household earner in CLI and Go forecasts.

  Calculation impact: Set guaranteedIncome.earnerIndex to use the recipient’s age for commencement and COLAs. For earners aged 70 and 64, assigning a $500.25 monthly age-65 pension to the younger member moves the first payment from month 1 to month 13. Existing unassigned plans keep the household clock.

- 47427b1: Model the survivor election on an assigned household pension in the CLI and Go API.

  Calculation impact: Assign a recipient and beneficiary to a pension with a 50% survivor election. A $500 monthly pension already in payment now supplies $250 per month following the recipient’s death and $0 after both deaths. Previously the unassigned pension kept supplying $500. Existing unassigned plans require no migration.

- 0fd9b78: Report annualized personal money-weighted return from the selected accounts’ saved statements and dated cash movements.

  Calculation impact: $1,000 gains 50%, receives a $9,000 midyear deposit, and then loses 20%, closing at $8,400. Cumulative time-weighted return is +20% while the household’s annualized personal return is −27.2592% and its dollar loss is $1,600.

- 7e29080: Accept a combined household forecast with the source version returned by a prior preview. Apps can detect changes to the reviewed Budget cash, scenario or selected statements before capturing a receipt.

  Calculation impact: a $40 increase in expenses reduces the example’s $2,000.50 opening net worth to $1,960.50. An app accepting the earlier sources receives a revision conflict and can present the updated result. The captured original still replays.

- 438b103: Export a checked USD deposit register to a plain-text hledger journal with category splits and transaction references.

  Calculation impact: A $1,000 opening, $81.27 split purchase and $5.13 refund close at $923.86. Moving a cent between categories changes their balances to $50.32 and $25.82 while cash stays at $923.86.

- b1cf5e3: Compare recorded portfolio performance with an optional household-selected USD benchmark at matched closing dates.

  Calculation impact: A $153 investment closing at $150.50 returns −1.634%. Against prices of 15.21 and 15.05 the difference is −0.582 percentage points. Removing a $3 fee changes that difference to +1.385 points. The new benchmark reports active return only for a supplied total-return series.

- ef8f907: Compare dated envelope installments in household priority order using one shared pool of assignable cash.

  Calculation impact: With $175 available, $120 insurance and a $266.67 roof installment, insurance first assigns $120 and $55. Giving the roof priority assigns it $175. Both quotes leave the ledger unchanged.

- bb737c6: Explore observed security performance with configurable rows, exact USD subtotals and a self-contained, interactive HTML export.

  Calculation impact: From two $50 positions closing at $65 and $45, selecting losses shows −$5 while household gain remains $10. Selecting gains shows $15. A known empty selection has a zero subtotal.

- ce661f7: Preview household rebalancing from selected accounts and their saved holdings.

  Calculation impact: an $8,000 equity IRA and $2,000 bond brokerage targeting 50/50 produce a $3,000 sale and bond purchase in the IRA and $0 estimated federal tax. The proposal preserves each account’s cash and reports incomplete statement details. Whole-dollar proposals from both interfaces leave any fractional dollar in a lot when rounding up would sell more than the holding.

- 2c1196e: Record settled taxable brokerage equity trades and reconcile their lots to dated statements.

  Calculation impact: buying ten shares at $50 with $5 commission and selling four at $60 with $2 commission realizes $36 and leaves six shares with $303 basis. Executions are internal transactions. Statement-based performance continues to use observed closes.

- af58030: Track a third party's share of a checking purchase, actual repayments and dated write-offs. Select reviewed outstanding claims as noncash assets in an Invest forecast and its portable receipt.

  Calculation impact: after a $300 trip and a $150 partial repayment, $850 cash plus $90 owed yields $940 net worth and $850 liquid net worth. Denying the last $90 raises household cost from $60 to $150. Receiving it instead brings cash to $940.

- c9b036d: Distinguish zero spending from a finite emergency runway.

  Calculation impact: Current runway months are null when the corresponding monthly spending is zero. Use runwayStatusCrisis and runwayStatusNormal to distinguish no_spending from finite. Positive spending with no liquid savings has zero months of coverage. With $12,000 saved, zero essential expenses and $1,000 in discretionary monthly spending, crisis runway has no spending denominator and normal runway is 12 months. A household with $999 and $1 of monthly spending has exactly 999 finite months.

  **Breaking**. Replace a comparison against 999 with a check for runwayStatusCrisis or runwayStatusNormal equal to "no_spending" before formatting months.

- b4f3f13: Estimate the benefit cash available when a worker continues earning after claiming Social Security and before full retirement age.

  Calculation impact: a 63-year-old earning $38,880 with a $1,200 monthly entitlement receives $7,200 in 2026 after work withholding. The included single-filer household has $6,120 in taxable benefits and finishes December with $52,860 in cash. At the $24,480 earnings limit, it receives all $14,400. Elect the annual test only for a gross entitlement.

- 2fea44a: Estimate retirement spending from selected categories on completed bank statements with the read-only Go and CLI operation retirement-spending-baseline. Inspect the source coverage and each monthly subtotal before copying the estimate to an Invest plan.

  Calculation impact: $600 and $450 of net groceries across two completed months yield $6,300 a year. Including a third completed zero month yields $4,200. A missing statement suppresses the estimate. Existing forecasts retain the household's saved spending assumption.

- 76be9ba: Compare multiple retirement spending levels against a monthly cash reserve using a saved Invest scenario and optional reconciled Budget history.

  Calculation impact: For a two-year, zero-return household with $16,000 in cash and a $4,000 reserve, $6,000 per year preserves the reserve exactly. Moving $1,000 into a qualified Roth account that pays in the final month leaves the same ending cash but only $3,500 one month earlier. The new comparison exposes that breach and identifies $5,700 as the highest feasible amount among the lower choices tested in the example. A zero closing cash balance can also conceal unpaid obligations. In the move-tax example, $30.69 of available cash leaves $0.01 unpaid on a $30.70 bill and disqualifies the spending choice.

- 7aa858b: Save and preview merchant category rules for new bank purchases. Explicit splits and matched schedules retain precedence.

  Calculation impact: A $32 assigned purchase and a matching $48 purchase yield $80 of grocery spending while the $500 opening balance closes at $420. With the rule disabled the second purchase remains uncategorized.

- 3534c67: Review original bank and card CSVs without transaction IDs. Choose a saved posting or give each real transaction its own durable reference. Link a later issuer ID after checking the receipt.

  Calculation impact: two $10 purchases reduce $1,000 to $980. One overlapping row and a $4 refund leave $984. A later bank-issued ID for an existing purchase preserves $984, while a confirmed third purchase leaves $974.

- f0a416e: Track each owner's Roth IRA conversion years when funding retirement spending.

  Calculation impact: An age-50 owner withdrawing $700 in the example pays $40 of additional tax in January 2026 on $400 of recent taxable conversion principal. The same $700 produces $0 additional tax in January 2027. Converted principal adds $0 ordinary income on either date.

- 160952d: Apply documented living-owner Roth IRA distribution exceptions to named retirement spending draws. Share qualified costs and lifetime first-home usage across the owner's Roth IRAs and show each exception's effect.

  Calculation impact: An age-50 single filer with $56,000 of other ordinary income draws $6,000 of earnings. $4,000 of eligible education expenses leave $720 ordinary and $200 additional federal tax, funding $5,080. When the same $4,000 qualifies for a seasoned first-home distribution, ordinary tax falls to $240 and spending reaches $5,560.

- 53e0f2d: Compare a Roth conversion with leaving the IRA untouched.

  Calculation impact: The development forecast transfers a specified amount at month end between named IRAs belonging to the same owner. Enter year, month and cash as the tax source. The converted amount stays invested. Required payments must be satisfied first. Unavailable principal is reported as unconverted. Insufficient cash for the incremental tax produces an error. Estimates include federal ordinary tax only. At age 65 with $55,000 of other income, converting $10,000 leaves $90,000 traditional, $10,000 Roth and $8,800 cash. Omitting the transfer leaves $100,000 traditional and $10,000 cash.

- ed20db4: Select the historical funding share for a spending estimate

  Calculation impact: The default remains 95%. Callers can request all historical windows or a different fraction.

- b213d2c: Add an optional per-security explanation of observed household portfolio gain.

  Calculation impact: A $100 portfolio ending at $110 reports a $10 gain. Two $50 securities ending at $65 and $45 contributed $15 and −$5; corrected $55 marks produce $5 apiece. The usual household and account returns are unchanged.

- 1be326b: Show the annualized personal return for each named security with complete marks and activity.

  Calculation impact: One $50 share plus a later $50 purchase becomes $110 at closing. The $10 gain yields a 10.0144%, 13.4878% or 19.9502% annualized security return as the second purchase moves from January to July to December.

- ee42cf9: Measure security performance in the household’s reporting currency using the dates of statement marks and settlements. Export an interactive private report in the same currency.

  Calculation impact: A USD security moving from $100 to $110 gains $10 in USD. At 0.80 and 0.70 GBP per USD it moves from £80 to £77, a £3 loss. A $50 midyear purchase at 0.75 and $160 closing value produce a £5.50 security loss and −5.5574% annualized personal return.

- 0460f50: Generate repeatable monthly retirement spending paths from paired real stock and bond observations. Each result includes source months, funding and unpaid amounts.

  Calculation impact: Starting with $200 and two $90 withdrawals, four independent paths in the example have a worst shortfall of $34. Preserving two-month blocks in the same history gives a worst shortfall of $2.50.

- 9e79337: Add an optional filing-unit age and MAGI election for household IRA taxes.

  Calculation impact: The 2026.3 rules edition includes age-based standard deductions and the 2025–2028 enhanced senior deduction. A single age-73 filer with $60,000 ordinary income pays $1,200 incremental federal tax on $10,000, compared with $1,550 using the default base-only assumption.

- 72e42d4: Account for separation in the year a worker turns 55.

  Calculation impact: For a distribution from the former employer’s qualified plan, enter the age reached during the separation calendar year. Before age 59½, an unknown separation year retains the conservative penalty estimate. Special public-safety exceptions and IRA distributions are outside this election. On $10,000 of taxable basis at age 57, separation in the age-55 year gives $0 additional tax. Separation in the age-54 year gives $1,000.

  **Breaking**. For a separated worker under 59½, send the age reached in the separation year to establish the age-55 exception.

- b1dde46: Calculate fixed annuitization using IRS mortality rates.

  Calculation impact: The default single-life annuity uses Table 4 mortality for the attained whole age and discounts end-of-year payments at the chosen rate. A supplied annuity factor overrides that table. The factor is displayed to four decimals and the payment uses the unrounded factor. The IRS age-50 example at 4% gives factor 18.1568 and an annual payment of $22,030 to the nearest dollar on $400,000.

  **Breaking**. Tax rules advance from 2026.3 to 2026.4. Without an explicit factor the age-50 example changes from $21,101.63 to $22,030.33. To replay an earlier estimate, use its original engine and rules edition.

- 99a9e91: Check a fixed SEPP election against both eligible monthly rates.

  Calculation impact: Enter the published 120% federal mid-term rates for each of the two months before the first distribution. The fixed-method ceiling is the greatest of 5% and those rates. A known rate can establish eligibility even if the other is missing. An exact ceiling requires both months. RMD has no rate election. A 6% election qualifies with eligible rates of 5.5% and 6.25%. With both months at 5.5%, the same election exceeds the limit.

  **Breaking**. Handle a null interestRateOk or maxInterestRate when monthly data is incomplete. Use interestRateStatus to distinguish missing data from the RMD method.

- 3994ad3: Project the taxable share of scheduled Social Security and the cash effect of a Roth conversion under an explicit household tax election.

  Calculation impact: With $24,000 benefits and $21,000 other income, a single 65-year-old now sees $85 baseline federal tax or $235 with a $1,000 conversion. Earlier plans retain their existing benefit cash treatment. The standalone Social Security tax specialist also limits first-band inclusion to half the gross benefit under IRS Publication 915.

- bf8a0b0: Split a posted bank purchase among spending categories and explicitly assign a credit as a refund.

  Calculation impact: A $75.50 purchase and $10 refund now show $65.50 net spending. Reclassifying a posting preserves the original cash movement and any Invest scenario linked to household cash.

- e6f0488: Allocate the 2026 family HSA ceiling across separate spouse-owned accounts and show how much room each owner has left.

  Calculation impact: Two eligible spouses age 55 or older with full-year family coverage can contribute $5,375 each. Their HSAs receive $10,750 and $100,000 of cash closes at $89,250 when the owners fund both deposits.

- 49c9080: Enter a recipient’s full survivor benefit in household plans.

  Calculation impact: A surviving recipient with $1,200 monthly own benefits and an elected $2,400 entitlement receives $2,400 total. Existing annual supplement inputs retain their meaning.

- eec49a7: Select nonmortgage debt payoffs for each insured person and honor an explicit zero allocation from household savings.

  Calculation impact: Selecting a $25,000 joint car debt increases a $980,000 coverage gap to $1,005,000. For the original $980,000 estimate, allocating $0 from $20,000 of cash increases the gap to $1,000,000. Omitting the asset election still derives household cash plus stocks. Term ladder rungs for small gaps are capped at remaining coverage.

- fbf1192: Read typed planning requests from a file or stdin

  Calculation impact: Command input convenience only. Financial results are unchanged.

- d1eb8aa: Export reusable taxable wash-sale replacement lots.

  Calculation impact: A $600 gain on replacement shares with a carried long-term holding period costs $90 at 15%, versus $132 when treated as short-term at 22%. Use replacementLots for the next sale.

- 687e280: Distinguish the pre-tax and designated Roth portions of one workplace 401(k) for a living participant.

  Calculation impact: A former employee age 75 with a $24,600 opening statement, half designated Roth, owes a $500 pre-tax RMD at divisor 24.6. An entirely pre-tax statement requires $1,000. An entirely designated Roth statement requires $0. A separate $500 qualified Roth payment adds $500 to cash without satisfying the pre-tax RMD or increasing taxable income.

- 84c1c30: Project distinct, owner-matched pretax 401(k)s and HSAs alongside the household's cash, brokerage and IRA balances. Each account retains its own statement date, contribution elections, distributions, ordinary and additional taxes. Annual reports reconcile the monthly flows.

  Calculation impact: a $25,500 former employer account at age 74 pays a $1,000 RMD on the 2026 Uniform Lifetime Table. A $100 qualified HSA reimbursement moves $100 into cash tax-free. Existing forecasts opt in by adding householdBenefits. The earlier aggregate hsaRetirement election again resolves its schema and transfers its projected balance at retirement.

- c422899: Forecast cash paid from a designated Roth 401(k) to a living participant or a beneficiary, using the Roth clock, unrecovered basis and applicable distribution terms.

  Calculation impact: Previously the workplace withdrawal election accepted qualified age-based distributions. With the new documented payout election, a $1,000 early distribution from a $10,000 Roth balance with $8,000 of basis recognizes $200 of earnings. At a 12% ordinary rate, the participant pays $24 of income tax and $20 of additional tax. A beneficiary with the same pre-clock payout pays $24 of income tax and $0 of additional tax. Existing qualified owner elections retain their calculation. The Treasury Single Life Table divisor for age 101 was corrected from 2.7 to 2.6. An existing inherited IRA with a $2,600 prior balance that uses this age now requires $1,000 instead of $962.96. Recalculate saved plans that use this divisor.

- a7add2c: Compare the resident-state tax on private 401(k) withdrawals when moving between Massachusetts and Florida in 2026. The household forecast posts each tax payment from the distributed cash and shows the account, payment date, state and taxable amount.

  Calculation impact: a household that withdraws $2,000 in June and $18,000 in August, with zero state basis and no remaining Massachusetts exemptions, pays $100 state tax if it moves July 1, $1,000 if it stays in Massachusetts, and $0 if it lives in Florida all year. Choose householdBenefits.stateTax to include these payments.

- d30250a: Choose the living owner’s RMD table per IRA in household and standalone projections. January reports each determination separately from the payment schedule.

  Calculation impact: A 75-year-old with $283,000 and a sole spouse beneficiary aged 60 divides by 28.3 and withdraws $10,000. The same balance with a non-sole beneficiary divides by 24.6 and requires $11,504.07.

### Patch Changes

- 3c457ab: Guide application developers through installed capabilities and the difference between incomplete net worth and an observed zero.
- cc9c35e: Reconcile a guaranteed annuity withdrawal to its benefit base.

  Calculation impact: For a variable annuity with a guaranteed lifetime withdrawal benefit, benefitBase is the contractual base used at payout. rollupBase preserves the amount before an applicable step-up. The account value remains separately available. At a 5% withdrawal rate, stepping up from $100,000 to $125,000 raises annual guaranteed income from $5,000 to $6,250.

- 9f37440: Measure the spending floor across the entire bond ladder.

  Calculation impact: Annual real floor is the minimum purchasing power covered in every modeled year by inflation-protected rungs held to maturity. A nominal-only year contributes zero to that contractual floor. First-year planned spending and the share of spending covered by TIPS are separate outputs. A two-year TIPS schedule of $60,000 then $10,000 secures $10,000 each year. With a $70,000 cost and 4% withdrawal assumption, the comparison uses $10,000 divided by $2,800.

- 7b733be: Base bond ladder coverage and first-year interest estimates on the funded maturities.

  Calculation impact: The example's $30,000 first-year floor covers 8.33 times a $3,600 market draw. Previously the placeholder $1 annual input yielded 0.00028 times. A zero-yield TIPS rung at zero inflation now earns zero even when an unrelated nominal Treasury assumption is positive.

- 959cd39: Align selected investment statements with Budget cash at the same close and capture these sources for offline receipt replay.

  Calculation impact: Combining January checking of $1,000 with a February brokerage statement of $500 after a $500 transfer previously counted $1,500. The CLI and Go API now reject these mixed dates. Selecting both February closes gives $500 checking plus $500 brokerage, or $1,000. Forecasts using independent cash remain available.

- b170c81: Correct the federal holding period in saved ordinary brokerage lots and retain the acquisition date and holding term on new sale receipts.

  Calculation impact: a $200 gain on a lot held one year plus one day could previously yield a $44 estimate instead of $30 when an older statement carried a short-term label. Rerun the account-backed rebalance to derive the holding term from the trade date. For a single filer with $100,000 of other 2026 taxable income the same $200 sold on the anniversary still yields $44. Older sale receipts retain their original fields.

- f512f4e: Read and run the CLI commands for each worked example with `planfi guide example NAME`. The release includes direct JSON requests for the retirement spending example.

  Calculation impact: Documentation and command discovery only. The forecast engine and financial operations use the same inputs and calculations.

- bc5c89b: Report the input filename or stdin, line and column when forecast JSON is malformed. Applications receive the coordinates in the versioned error response.
- 3ac918b: Add pinned private-release installation instructions for Python and Go and runnable examples that verify all thirteen saved forecast rows after a Budget edit.
- f954818: Use effective annual asset fee retention in historical spending backtests.

  Calculation impact: A flat $10,000 portfolio with a 1% annual fee and zero spending now closes at $9,900.00 after twelve months, previously $9,900.91. Rerun historical comparisons using a nonzero fee.

- 9a7752f: Apply Treasury's electronic-only purchase limits to the 2026 I-bond ladder.

  Calculation impact: Rules edition 2026.1 caps a $15,000 one-owner target at $10,000. Edition 2026.0 also counted a discontinued $5,000 paper-refund purchase. Recalculate ladders exceeding the electronic limit.

- 9fad5fd: Model electronic I bond accrued and redeemable balances using the assumed composite rate.

  Calculation impact: A $1,000 bond at 4% previously showed no spendable money at 12 months. It now shows $1,030.10 after the three-month interest forfeiture. Recalculate early redemption and tax estimates.

- 0f17d77: Use the prior December close for inherited IRA annual minimums.

  Calculation impact: A $316,000 IRA with a 55-year-old designated beneficiary and a 10% loss previously projected a $9,000 minimum. The corrected minimum is $10,000. Recalculate affected schedules.

- db0f058: Make the documented `ops list` discovery command available alongside `ops catalog`. Both list the same operation names, descriptions and household access without opening a household database.

  Calculation impact: This change affects CLI discovery and its offline help.

- ded5fe9: Size a conversion at a Medicare income threshold.

  Calculation impact: The 2026 Medicare estimate uses 2024 MAGI and assumes twelve months of both Part B and Part D for one single filer or two joint filers. Reported surcharges exclude standard and plan-specific premiums. Headroom is the additional income possible before the surcharge rises. At $109,000 a single filer has zero headroom. At $109,001 the extra monthly cost is $81.20 for Part B and $14.50 for Part D, or $1,148.40 per year.

- 9bf39b1: Use the actual remaining mortgage principal to calculate interest saved by early repayment.

  Calculation impact: A $201 loan with two months left at 12% APR and $50 extra monthly previously showed $0 in savings. It now shows $0.50. Recalculate comparisons with a partial final installment.

- a29199c: Correct the investment alternative for actual mortgage prepayments

  Calculation impact: Early payoff stops later hypothetical deposits. Oversized payments are capped at the outstanding principal.

- a7d0698: Separate plan appreciation from investment income.

  Calculation impact: On a qualifying employer-stock sale, only appreciation after distribution enters net investment income. Enter otherSaleYearMagi before the modeled distribution and sale income; the default uses the entered ordinary income as a proxy. A zero holding period assumes both occur in the same tax year. An immediate sale of $1 million with $100,000 plan basis has $900,000 of plan appreciation and $0 NIIT. At a later sale for $1.01 million, the maximum NIIT on the extra $10,000 is $380.

- 791411f: Ship a reproducible benchmark for bank reconciliation, Roth conversion tax and Budget-to-Invest receipt replay, and explain the opening forecast row in the developer trial.
- c95ff5d: Ship an offline financial decision conformance suite with the examples and run it in contributor and packaged release checks.

  Calculation impact: The suite checks the existing CLI against independently derived statutory, investment-policy and settlement outcomes. It reports unsupported scenarios explicitly.

- 4b9432b: Fund rebalancing trades from actual proceeds within each selling account.

  Calculation impact: An $8,000 IRA equity position and $2,000 taxable bond position targeting equal weights now generate a $3,000 IRA bond purchase. Previously the purchase appeared in taxable despite the proceeds being in the IRA. Recalculate multi-account trades.

- 12b49e8: Estimate rebalancing tax across the household's proposed taxable sales

  Calculation impact: Recognized gains and losses are netted, gains stack across brackets, and assumed pre-trade MAGI can cross the NIIT threshold.

- 43b9925: Allocate new contributions before rebalance sales

  Calculation impact: Contribution directions now reconcile to cents and trades reflect residual drift.

- 846f181: Validate target uniqueness and replacement-purchase dates before planning rebalancing trades.

  Calculation impact: Two 50% target rows for the same class previously produced a plan targeting only 50% of assets. The calculator now identifies the repeated class. Combine its weights into one row and correct invalid dates before recalculating.

- 2761399: Apply inclusive allocation bands to the entered decimal portfolio weights before and after contributions.

  Calculation impact: A $55,000 stock and $45,000 bond portfolio targeting equal weights with a five-percentage-point band now stays invested. Previously it could recommend a $5,000 stock sale at the endpoint. A $55,001 stock position in a $100,000 portfolio still crosses the band.

- 59e0030: Solve conventional property IRRs beyond the former search interval

  Calculation impact: The property IRR and reinvested-rent breakeven use the same cash flows and rate. Ambiguous streams retain the labeled fallback.

- 258bae8: Tax the stock sale in its payment year.

  Calculation impact: The plan basis adds ordinary income in the distribution year. Plan appreciation realized on sale receives long-term treatment; additional gains use the post-distribution holding period. A zero holding period means the same tax year. For a fractional year, set saleInDistributionYear explicitly if the sale occurs that year. Enter saleYearOrdinaryTaxableIncome before the modeled basis and gains to override the income assumption. With $60,000 taxable basis, a $70,000 immediate sale and $0 other taxable income, the $10,000 gain adds $1,500 of federal tax for a single filer.

## 0.1.0-rc.25

### Minor Changes

- 6f35aa3: Project employee and employer contributions, voluntary retirement withdrawals and required minimum distributions from the same owner-held traditional accounts. Run `planfi ops example retirement-account-lifecycle | planfi --json ops forecast` for a two-owner example. Go and CLI callers can read each owner's RMD in nominal and first-projection-year USD.

  Calculation impact: Two owners starting with $30,000 each and zero return would have a $1,219.51 first RMD for the older owner under the opening-balance-only assumption. Opting into $6,600 of first-year contributions per owner and two years of $12,000 annual household withdrawals brings each prior December balance to $24,600. The older owner’s first RMD becomes $1,000 and counts toward that year’s gross withdrawal target. Existing plans opt in by adding owner contribution schedules or a household withdrawal target.

## 0.1.0-rc.24

### Minor Changes

- 368524e: Model owner-held traditional IRA distributions in a household forecast. Follow the gross distribution into estimated federal tax, household spending and cash with the new `ops example household-rmd` case. Field-specific request errors expose an optional JSON Pointer for CLI and Go callers.

  Calculation impact: Opting in with a $265,000 IRA and the sample age-73 owner produces a $10,000 first-year distribution, $1,200 of incremental federal tax and $6,000 of annual spending. The first year ends at $257,800 net worth, including $2,800 cash. Plans that omit the new election keep their existing cash flows and monthly JSON shape.

## 0.1.0-rc.23

### Patch Changes

- d59a74b: Reproduce a one-year savings forecast from the README, the offline first-session guide, or the developer integration guide. The examples show the dollar result, a single input change, and equivalent Go and JSON interfaces.

## 0.1.0-rc.22

### Patch Changes

- 84b166c: Correct historical portfolio longevity summaries and reject invalid backtest assumptions in Go and the CLI. Missing or incompatible historical results now return a diagnostic when comparing early returns.

  Calculation impact: Two historical windows that fund one and two monthly withdrawals now report a median of 1.5 months. Invalid allocation fractions, such as 60 entered for 60%, return an error.

## 0.1.0-rc.21

### Minor Changes

- e5923c4: Project daily household cash and assess a chosen reserve across calendar months. Use `project-cash-calendar` for a supplied schedule or `budget-calendar` for a saved household. Both return dated postings, known or unknown balances, consecutive shortfalls and recovery dates. Go applications can call the same typed operations in process.

  Calculation impact: A household opening January with $1,000, paying $1,200 rent on the 5th and receiving $1,500 on the 15th closes ten days below a $500 reserve. Its largest gap is $700. Moving payday to the 3rd removes the shortfall while preserving the $1,300 closing balance.

## 0.1.0-rc.20

### Minor Changes

- fd64f97: Discover the stdin operations with `ops catalog`, inspect their Draft 2020-12 request and result schemas with `ops schema NAME`, and check a forecast request with `ops validate-forecast`. Field-specific modeling notes explain assumptions such as care episode probabilities, account distributions and future property funding. The offline scenario guide maps common decisions to a runnable calculation.

  Calculation impact: Uninsured care incurred before retirement now uses available household resources. A $12,000 episode reduces $20,000 cash to $8,000 in a working household with zero growth and other flows. Monthly `workingCareSpending` is separate from `retirementSpending`. Unpaid consumer installments carry outstanding interest and principal, and `debtService` reports the paid, extra, interest, balance and overdue amounts. In the new `care-and-debt` example, $335 in liquid assets pays $215 of care, $100 on a mortgage and $20 of a consumer loan minimum. The first month closes with $80 past due on that consumer loan.

  Recalculate saved projections containing care or consumer debts. Capture new receipts with format 4 and the new engine. Older receipts replay with the release that generated them.

- 8f4978e: Show the first past-due month and peak and closing loan arrears in forecast summaries and decision comparisons. A household can meet its stated spending goal while missing a contractual loan payment. Use both signals when displaying whether a plan stayed current.

  Calculation impact: In the care-and-debt example the household funds the entire first month's care but falls $80 behind on the consumer loan. The summary now identifies month one as the start of arrears. The additional evidence reads the same monthly balances as the detailed forecast.

## 0.1.0-rc.19

### Minor Changes

- 129b2fe: Recalculate saved plans with household Social Security, care or bridge coverage, retirement withdrawal strategies, or real estate. Model a future home’s cash equity and inspect past-due mortgage installments in monthly balances. Use calendar coverage and reconciliation details for Budget and supply an expected revision when changing a scenario’s Budget cash selection. Forecasts and comparisons honor context cancellation during calculation. Format 3 receipts verify the calculated rows and a SHA-256 digest covering the scenario, revision, timestamp and captured inputs. Store the digest separately when an app needs an independent integrity check.

  Calculation impact: A household buying a $200,000 home with a $150,000 mortgage now spends $50,000 from cash at closing. An entirely unpaid $12,000 zero-interest mortgage with $100 monthly installments still has $12,000 outstanding after a year, including $1,200 past due. A $1 million portfolio with a 4% initial spending rule and zero returns closes the first retirement year at $960,000 in the age-73 case. In the 2026 single-filer tax-lot example, a $100,000 short-term gain above $10,000 of existing taxable income leaves $83,002 of a $101,000 sale after federal income tax.

  Review benefit ownership in multi-person plans, policy periods in care scenarios, and replacement-lot data in tax-lot requests. Regenerate receipts and client response fixtures with the new engine version.

## 0.1.0-rc.18

### Minor Changes

- e00fff8: **Breaking**. Specialist calculators reject unrecognized fields and unsupported year inputs. Applications can inspect the input error path and the applicable rules metadata. Saved scenarios support per-scenario revision checks, forks, single-field edits, comparison and archiving. Go and JSON expose monthly retirement funding, decision comparisons and optional yearly stock returns and coverage premiums.

  Calculation impact: With $100 invested, zero returns and $100 of monthly retirement spending, the first month is funded and the following eleven leave $1,100 unpaid. A $200 monthly target instead leaves $2,300 unpaid. Equal ending balances previously obscured that difference. Spending above the partial-retirement withdrawal cap now counts as unmet. A one-year stock override of -0.20 turns $25,000 into $20,000 before applying the ongoing rate in subsequent years. Recheck partially retired plans and correct any rejected calculator fields before upgrading.

## 0.1.0-rc.17

### Patch Changes

- 3b01d0d: Accept negative stock-return assumptions in guided Invest setup. Enter -20 at the percentage prompt for a 20% annual loss.

  Calculation impact: The guided flow now saves the same -0.20 annual assumption already supported by the shared engine. A $25,000 stock balance falls to $20,000 over one year with no deposits. Existing projections keep their results.

## 0.1.0-rc.16

### Minor Changes

- 9eb74bb: Model negative annual stock returns in the shared plan and try the bundled one-year-stock-loss example. Both forecast commands report invalid_input for out-of-range plan values. Monthly forecasts now expose total household debt and each financed purchase’s balance in USD.

  Calculation impact: A 20% loss on $25,000 in stocks with no contributions now returns $20,000 at month twelve. Earlier releases rejected that input. Accepted nonnegative return assumptions and existing balances keep their results. The new debt total includes property mortgages.

  Breaking for Go code comparing MonthBalance with == or using it as a map key: the new PurchaseLoans slice makes the row non-comparable. Use row.Equal(other) for value comparisons and a month index for a map key.

## 0.1.0-rc.15

### Minor Changes

- c1adc14: Discover synthetic forecast requests with `planfi ops examples`. Pipe `planfi ops example NAME` into `planfi --json ops forecast` to project monthly savings, a mortgaged home with pension income and debt, or a financed car at retirement. The integration guide shows how to edit one assumption and compare the outcomes using the binary.

  Calculation impact: The named requests use the existing Invest examples and calculation engine. The retirement-and-car request includes month 13, when the first installment and retirement spending leave $866.67 in cash and $5,900.00 in net worth.

## 0.1.0-rc.14

### Minor Changes

- 5b4ddcc: **Breaking**. Use one Invest plan across the CLI, Go library and typed operations. Monetary inputs use USD decimal strings, per-unit prices support subcent precision, and public plan fields cover all 96 Invest sections. Forecast receipt format 2 carries the canonical effective plan. See the Invest operations guide for the updated fields and migration examples.

  Calculation impact: Equivalent inputs reproduce the same monthly balances. The synthetic $30,000 sample reaches $36,187.26 in month 12 and the financed-home and pension case opens at $201,800.00. Inputs that would lose precision now report an error before calculation.

### Patch Changes

- 5b4ddcc: Use one editable typed forecast request for the investment demo and ops example. Show how to reproduce the ten-year comparison from the API. Extend the Go household example through a Budget edit and receipt replay.

  Calculation impact: The shared sample gives the same ten-year net worth in both entry points, $105,166.52 at $300 per month and $136,039.15 at $500 per month.

## 0.1.0-rc.13

### Patch Changes

- 59d4395: Show the memory adapter in the Go quickstart and runnable household example. The CLI help and offline guides now show how to capture a JSON receipt, persist the result object, and replay every row from shell or Python.

## 0.1.0-rc.12

### Minor Changes

- 18132f7: Select Budget cash on any household store with Go's Household.UseBudgetCash or the use-budget-cash JSON operation. Both support linking, copying, unlinking and inspecting dated cash evidence. The integration guide and runnable Go example demonstrate selecting a month before capturing a forecast.

  Calculation impact: The new interfaces use the same cash-selection logic as Invest. A February closing balance of $1,100.07 supplies exactly $1,100.07 to the saved forecast. Independent scenarios retain their cash assumption until their caller selects Budget cash.

## 0.1.0-rc.11

### Minor Changes

- 5955e29: Breaking during preview: Budget records now represent opening cash with a known/unknown observation. Replace a Go nil check with `records.OpeningCash.Value()`. In JSON, check `openingCash.status` and read the record under `openingCash.value` when known. A known zero retains its amount, date and edit revision.

  Go and JSON plans accept typed pension income, debts and owner-occupied properties with optional mortgages. The release includes six independently worked financial cases and a developer integration exercise.

  Calculation impact: Existing plan calculations are unchanged. The new fields feed the existing projections. With the supplied advanced plan, opening net worth is $201,800.00 and month one closes at $201,500.25 through either Go or the CLI. The Budget change affects the representation of missing evidence, with no change to cash balances or stored data.

## 0.1.0-rc.10

### Minor Changes

- Calculation impact: Reload editable Budget records and their current revisions in Go or JSON. Typed operation failures now distinguish invalid input, revision conflicts and missing scenarios. Capture a forecast receipt and replay it offline with frozen assumptions, prices, returns and the matching engine release. Custom Go CLIs can add quote providers alongside the built-in adapters. These interfaces preserve the existing forecast result format. An external-package test compares the original and replayed monthly balances after the live quote changes.
- **Breaking for integrations that require numeric durations on incomplete payoff plans.** Check `paid_off` before reading `months_to_debt_free` or `years_to_debt_free`. Accept null for those fields and for `interest_saved_avalanche_vs_snowball` when a comparison cannot finish. Completed plans retain numeric results.

  **Could this upgrade change a user's answer?** Yes. Recalculate cash projections, embedded historical results and debt-payoff comparisons made with earlier releases.

  - Cash contributions post at each month-end. Starting from zero with $100 monthly deposits, 12% effective annual growth and no withdrawals, month one changes from $94.89 to $100.00 and month twelve from $1,200.00 to $1,264.65. The twelve-month sample household net worth changes from $36,181.77 to $36,187.26.
  - Debt-payoff strategies allocate the full household payment budget across all outstanding debts, including accounts whose minimum payment alone cannot cover interest. A $1,000 payment that finishes a zero-interest $1,000 loan frees the next month's budget for a second $100 loan at 12% APR with a zero minimum. The payoff estimate changes from one month and $0 interest to two months and $2.01 interest. Check each strategy's `paid_off` or `status` before using its duration. Incomplete strategies return null for the months and years to debt freedom. The savings comparison is null unless both strategies finish.
  - Each forecast row now uses its own remaining retirement months, balance, spending, and allocation for historical windows. With twelve flat market observations, eleven months into a one-year retirement, the embedded test now evaluates twelve one-month windows. It previously reused the opening result with one twelve-month window.

- **Breaking during the private preview.**

  Calculation impact: real-city rental lookups now require a caller-supplied observation. The offline example "Sample Harbor, NC" assumes $100 a night and 50% occupancy, producing $18,250 gross revenue over 365 nights. A previously bundled real-city lookup now returns a missing-market error until you import that city's rate and occupancy. Forecasts using explicit property assumptions keep their inputs. The data guide includes the import format.

### Patch Changes

- Document how to pin the calculation engine, reproduce a saved result and interpret calculation changes in future releases. The release workflow keeps the documented Go install pin in sync. Calculation changes now require an impact note on the core engine paths.
- Calculation impact: Correct financial projections for lifestyle purchases, including scheduled vehicles, vacation properties and boats. A household with $2,000 in brokerage that buys a $20,000 car using an $18,000 loan previously showed $20,000 net worth at closing. It now shows $2,000, with $18,000 outstanding. Loan principal, interest and actual cash payments are tracked through payoff, including zero-interest financing.

  A household starting retirement with $1,200 can fund twelve $100 monthly withdrawals. Previously a $100 boat scheduled after the final withdrawal appeared as an asset and made the last retirement payment look unpaid. Now all twelve withdrawals are funded and the boat purchase is skipped. Re-run affected forecasts and compare the updated balances, goal funding and retirement shortfalls before relying on a previously saved result.

- Calculation impact: saved balances and forecasts are unchanged. A matching review previously rejected on Intel because a return fraction differed by 0.0000000000000000555 now verifies. USD amounts must agree to the cent, continuous rates to 1e-12 in their reported units, and dates, counts and decisions exactly.
