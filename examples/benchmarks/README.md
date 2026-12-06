# US household decision benchmark, protocol 1

**Run dated December 2, 2026.** Run `python3 examples/benchmarks/verify.py ./planfi` from a checkout or unpacked source with the account-aware Roth conversion and bank-statement operations. Each invocation uses a disposable SQLite household. The three checks also run in Contributor checks. The comparison covers these particular tasks and editions. A general ranking of financial planning products would require a broader protocol.

## Marketplace subsidy and a Roth conversion

A single 60-year-old starts with $100,000 cash and $100,000 in an IRA, $62,600 ordinary income, equal baseline spending, and $14,655.60 annual silver benchmark premiums. A $1 conversion raises federal ACA MAGI over the 2026 income limit. Both the native Owl/HiGHS run and PlanFi produce $6,234.96 versus $14,655.60 net premiums and $88,433.04 versus $80,012.28 closing cash. Compare annual balances. PlanFi posts full premiums monthly and credits in December. The existing Owl reproduction below includes both cases.

## Retirement conversion

Owl 2026.11.19, HiGHS 1.16.0, 2026 federal rules. One unmarried filer born January 2, 1961, zero growth, fees and inflation, $55,000 ordinary income, $55,000 expenses, $10,000 taxable cash, $100,000 traditional, $0 Roth. Fix conversions at $0 or $10,000 and fund taxes from cash. No state tax or Medicare premium. Owl requires two years, fixes conversions explicitly in both years, and solves both scenarios to optimality. Compare the first calendar year. PlanFi posts the conversion in January. Zero growth makes timing within that year neutral.

| Ending 2026 | Fixed $0 | Fixed $10,000 |
|---|---:|---:|
| Owl federal ordinary income tax | $3,454 | $4,654 |
| Cash after all income taxes | $6,546 | $5,346 |
| Traditional IRA | $100,000 | $90,000 |
| Roth IRA | $0 | $10,000 |

The $24,150 deduction includes $16,100 standard, $2,050 age addition and $6,000 senior deduction. Both cases put the extra $10,000 in the 12% band. Both engines independently calculate $3,454 on the original income and $1,200 more for the conversion. The verifier supplies the same $10,000 opening cash, $55,000 gross income, zero withholding and $55,000 spending to PlanFi. It checks both tax totals and all six ending balances. [Replay the complete financial inputs](../baseline-income-tax.json)

The headless Owl run took 104 seconds of agent time including installation in a preprovisioned environment. Setting a conversion amount alone leaves it available to the optimizer. The fixed-conversion flag was needed. The full user interface, alternate solvers and unrelated planning features were outside this trial.

Use a fresh Python 3.12 environment, install the pinned headless dependencies, then install the Owl wheel and run the same solver. The 2026 clock anchor is part of the fixture. [Owl distribution](https://pypi.org/project/owlplanner/2026.11.19/)

```sh
python -m pip install -r examples/benchmarks/owl/requirements.txt
python -m pip install --no-deps owlplanner==2026.11.19
python examples/benchmarks/owl/compare.py
```

## Bank transaction import

GnuCash 5.10, OFX 1.02, USD, zero fees and interest. Starting cash $1,000, January 10 deposit $200, January 16 debit $75.50. The bank reports $1,124.50 on January 31. GnuCash stored three checking splits including opening cash. Its native importer matcher detected both FITIDs on re-import. The reconciled register still contained three splits after closing and reopening the book. PlanFi imports the identical statement and confirms both rows are duplicates on the second pass.

The agent took 4 minutes 3 seconds including setup. The adapter uses libofx parsing, the GnuCash accounting engine and the native duplicate matcher. The adapter supplies the account mapping and reconciliation approval. The graphical import wizard and fuzzy matching were outside the trial. Run on Debian with GnuCash 5.10, its Python bindings, libofx development headers and a C compiler installed. Use a fresh directory to preserve any existing book. [GnuCash importer contract](https://github.com/Gnucash/gnucash/blob/5.10/gnucash/import-export/import-backend.h)

```sh
trial=$(mktemp -d)
cp examples/benchmarks/gnucash/{run.sh,ledger.py,parse-ofx.c,statement.ofx} "$trial"
(cd "$trial" && bash run.sh)
```

## Budget to Invest and first-time integration

Both independent agents used the existing developer trial on Debian 13.7 x86-64 with release 0.1.0-rc.25. They started with $25,000 invested and $5,000 standalone cash. Linking January's $1,400 Budget cash changed starting net worth from $30,000 to $26,400. Each edited the opening Budget assumption and replayed every one of the 13 original rows.

| Simulated first-time integration | Time | Live result after edit | First point of confusion |
|---|---:|---:|---|
| Go 1.26.5, memory store | 87 s | $26,777.35 | Tagged module versus ZIP installation. The accessible Go toolchain and cached module mirror were needed. |
| Python 3.12.14, CLI and SQLite | 58 s | $26,735.19 | Finding the runnable example in the extracted archive. Used a locally cached, checksum-verified ZIP. |

Both agents checked that January's linked cash is the January 31 close while forecast row 0 is the starting point of the Invest projection. Row 12 is after twelve projected months. For the repeatable current-source workflow, the verifier links the actual $1,124.50 bank close, records a forecast, changes Budget opening cash by $100 and replays the original. The resulting opening net worth amounts are $26,124.50 and $26,224.50. This exercises the path from posted transactions into an investment plan.

These initial runs used cached copies. Two further independent agent simulations fetched the private release using empty install directories. The [acquisition observations, commands and complete replayed rows](acquisition/README.md) record each run separately. Human onboarding and acquisition outside the private repository remain unverified. This saved-household workflow was evaluated only in PlanFi. Support for equivalent receipt replay in the two peer products is unassessed. [Fresh-install trial](https://github.com/KameronKales/planfi-cli/issues/161) · [Bank transfer reconciliation](https://github.com/KameronKales/planfi-cli/issues/159)

### Split purchases and refunds

Actual Budget's headless API `@actual-app/api@26.12.0` was run in a disposable local budget with the January checking example. It recorded one $75.50 split purchase, with $50 in Food and $25.50 in Household, and a later $10 credit to Food. Actual reported category spending of −$40 and −$25.50 and a $1,134.50 balance after a $1,000 opening and $200 wage payment. PlanFi displays purchases less refunds as positive net expenses. The signed bank balance and magnitudes agree. The scripts use no bank connection or sync server.

Install the pinned package in a scratch directory, set `ACTUAL_API` to its absolute `node_modules/@actual-app/api` path, and run `node examples/benchmarks/actual/split-refund.cjs`. Run `python3 examples/financial-cases/check_conformance.py ./planfi` to reproduce the PlanFi comparison. [Actual split transactions](https://actualbudget.org/docs/transactions/split-transactions/) · [Actual refunds](https://actualbudget.org/docs/budgeting/returns-and-reimbursements/)

### Fund and move categories

Actual Budget API 26.12.0 and PlanFi were run on the same invented cash flows. Both returned $850 cash and $500 unassigned after a $150 grocery debit. Both carried $300 for repairs and $50 for groceries into the next month and moved $25 to groceries with no bank posting. Set `ACTUAL_API` as above and run `node examples/benchmarks/actual/envelopes.cjs` to reproduce this comparison. The comparison covers positive balances. PlanFi carries a category deficit until it receives additional funding or a refund. [Actual budgeting](https://actualbudget.org/docs/budgeting/)

### Checking and credit-card liability

GnuCash 5.10 produced the [recorded balances](gnucash/card-observed.json) from both published card fixtures. With the GnuCash Python bindings and the existing libofx reader from `gnucash/run.sh` available, run `/usr/bin/python3 examples/benchmarks/gnucash/card-register.py /path/to/parse-ofx`. The peer books purchases and refunds against groceries and the payment against checking. Both payments leave $900 in net assets. The normal offline verifier compares the PlanFi register, category spending and cash against these observations.

The Owl comparison also runs a 73-year-old in 2026 with a fully pretax $265,000 traditional IRA, $55,000 annual ordinary income and spending, $10,000 opening cash and zero growth. With no gift, Owl reports a $10,000 household payout, $65,000 MAGI, $4,654 federal tax and $15,346 year-end cash. At $4,000 of direct charitable giving before the required payment, it reports $6,000, $61,000, $4,174 and $11,826 respectively. Both runs close the IRA at $255,000. The comparison uses the same standard deduction and holds Roth conversions at zero. [Owl charitable distributions](https://github.com/mdlacasse/Owl/blob/main/info/modeling-capabilities.md)

The merchant-rule comparison imports two dated purchases with distinct payee suffixes and replays the second. Execute `actual/merchant-rules.cjs` with `@actual-app/api@26.12.0` installed. Actual and PlanFi both report $80 groceries and $420 cash from $500 opening. The PlanFi example explicitly categorizes the first purchase.

The brokerage comparison posts a purchase and sale into native GnuCash 5.10, runs its lot scrubber and reads its cash, remaining shares and realized gain accounts. Regenerate `gnucash/brokerage-observed.json` with the GnuCash Python bindings by running `python3 gnucash/brokerage-trades.py`. The ordinary benchmark checks both commissions against the public PlanFi posting operation from fresh temporary households.

### Work while receiving retirement benefits

RetireGolden `2e0955c0ec77d6df743cd5262bd1e23251f36308` and PlanFi use a 63-year-old already drawing $1,200 a month in 2026. At $24,480 in wages both pay twelve checks. At $38,880 both pay six. The peer comparison uses whole-check cases. For partial checks, the PlanFi projection allocates the annual charge to the earliest payable months. To reproduce the observation, bundle the pinned peer’s `packages/engine/src/socialSecurity/earningsTest.ts` using esbuild with `--bundle --platform=node --format=esm --outfile=/tmp/retiregolden-earnings.mjs`, then run `RETIREGOLDEN_EARNINGS=/tmp/retiregolden-earnings.mjs node examples/benchmarks/retiregolden/earnings.mjs`. The offline verifier compares all 24 monthly payments against the recorded result. [Pinned peer calculation](https://github.com/RetireGolden/RetireGolden/blob/2e0955c0ec77d6df743cd5262bd1e23251f36308/packages/engine/src/socialSecurity/earningsTest.ts)

The full retirement age adjustment compares 24 payments and two credit counts with the same pinned RetireGolden revision. Bundle `claimFactor.ts` beside `earningsTest.ts` using the same esbuild flags. Set `RETIREGOLDEN_CLAIM` and `RETIREGOLDEN_EARNINGS` to those two bundles and run `node examples/benchmarks/retiregolden/fra-adjustment.mjs`. The peer's own work deduction, credit callback and reduction factor produce $1,470 from July with one fully withheld month and $1,480 with an additional $1 partial month. The matched awards are exact whole dollars. SSA rounds the reduced retirement rate down to the dime and the final gross payment down to the dollar. [Pinned peer claiming factor](https://github.com/RetireGolden/RetireGolden/blob/2e0955c0ec77d6df743cd5262bd1e23251f36308/packages/engine/src/socialSecurity/claimFactor.ts) · [SSA reduction formula](https://secure.ssa.gov/poms.nsf/lnx/0300615101)

For the midyear worker, rerun the same peer script with `--midyear`. Its annual engine has no nonservice-month input. At $24,480, both engines pay the six entitled July–December checks ($7,200). With $40,000 of countable earnings in SSA’s June retirement example the pinned peer allocates the annual excess to all six checks ($0 paid). SSA protects July–September from that charge, so PlanFi pays $3,600. The observation captures both peer results, including all twelve months. [SSA’s 2026 worked example](https://www.ssa.gov/benefits/retirement/planner/rule.html) · [Pinned annual earnings test](https://github.com/RetireGolden/RetireGolden/blob/2e0955c0ec77d6df743cd5262bd1e23251f36308/packages/engine/src/socialSecurity/earningsTest.ts)


The term-loan controls use GnuCash 5.10 checking, liability and interest accounts. To regenerate the stored observations, run `python3 gnucash/lender-loan.py` with the native GnuCash Python bindings and XML backend available. The verifier compares both principal amounts to the PlanFi register and exercises duplicate imports and a linked forecast. [GnuCash loan guide](https://www.gnucash.org/docs/v5/C/gnucash-guide/loans.html)

### Cash dividends and reinvestment

Run `/usr/bin/python3 examples/benchmarks/gnucash/dividends.py` with the GnuCash 5.10 Python bindings to regenerate `gnucash/dividend-observed.json`. Its two balanced books buy ten $50 shares with $1,000 opening cash, then post $50 dividend income. One book keeps the payment in cash. The other buys one additional share. The verifier compares settled cash, shares, basis, ending value and income against PlanFi's reconciled statement and performance report for each book. [GnuCash investment guide](https://www.gnucash.org/docs/v5/C/gnucash-guide/invest-dividends1.html)

The same GnuCash 5.10 ledger now varies the payment to $12.50 and $25, buying 0.25 and 0.5 shares at $50. PlanFi reconciles the resulting $1,012.50 and $1,025 observed closes, share quantities and aggregate cost basis. Run the generation and verification commands above to reproduce the two additional observations. [FINRA fractional shares](https://www.finra.org/investors/insights/investing-fractional-shares)

### Spend regular Roth contributions before age 59½

RetireGolden at `2e0955c0ec77d6df743cd5262bd1e23251f36308` split draws of $9,000, $10,000 and $11,000 against $10,000 regular contribution basis for owners aged 50 and 60. At age 50 only the $11,000 case produces $1,000 of taxable earnings and $100 additional tax. Its age-60 proxy does not affect the two tested ages. Reproduce the recording by bundling the pinned `packages/engine/src/strategies/rothBasis.ts` using esbuild with `--platform=node --format=esm --outfile=/tmp/retiregolden-roth.mjs`, then running `RETIREGOLDEN_ROTH=/tmp/retiregolden-roth.mjs node examples/benchmarks/retiregolden/roth-basis.mjs`. [Peer source](https://github.com/RetireGolden/RetireGolden/blob/2e0955c0ec77d6df743cd5262bd1e23251f36308/packages/engine/src/strategies/rothBasis.ts)

The same pinned RetireGolden module and PlanFi both allocate $700 across the two accounts in `examples/roth-conversion-recapture.json` and report $0 taxable earnings. In 2026, $400 of the withdrawal reaches a 2022 conversion with $400 previously taxable and $100 nontaxable principal. Form 5329 directs taxpayers to take the previously taxable portion first. The recapture base is $400, so PlanFi charges $40 and the household funds $660. RetireGolden multiplies the $400 draw by the layer's taxable share of 400/500, producing a $320 base, $32 additional tax and $668 cash. In January 2027 the five-tax-year period has ended and both engines fund $700 with $0 additional tax. [Pinned peer allocation](https://github.com/RetireGolden/RetireGolden/blob/2e0955c0ec77d6df743cd5262bd1e23251f36308/packages/engine/src/strategies/rothBasis.ts#L158-L173) · [IRS Instructions for Form 5329, Part I, line 1, Roth IRA recapture](https://www.irs.gov/instructions/i5329) · [IRS Publication 590-B, ordering and aggregation](https://www.irs.gov/publications/p590b#en_US_2025_publink100089915)

Use the compiled peer module from the preceding command and run `RETIREGOLDEN_ROTH=/tmp/retiregolden-roth.mjs node examples/benchmarks/retiregolden/roth-recapture.mjs`. Compare its output with `retiregolden/roth-recapture-observed.json`. The observation records the pinned source hash, both gross draws, ordinary earnings, additional tax and net cash.


Regenerate `gnucash/escrow-observed.json` with the native GnuCash 5.10 bindings and `python3 gnucash/lender-loan.py --escrow`. The two balances before and after the tax payment independently constrain checking, restricted escrow, debt, spending and net worth.

### CSV exports with a bank reference

Actual Budget 26.12.0 parsed the two invented CSV exports with its native file importer. The adapter explicitly mapped the ISO date, quoted merchant, signed amount and bank-issued reference. Its import API added 2 rows, then 1, then 0 on replay. PlanFi matches the observed checking balances of $1,124.50, $1,134.50 and $1,134.50. The comparison covers stable bank IDs. If references are absent, PlanFi requires the household to review and supply them. With the pinned API installed, run `node examples/benchmarks/actual/bank-csv.cjs` to reproduce the [observed rows and balances](actual/csv-observed.json). [Actual file imports](https://actualbudget.org/docs/transactions/importing/)

Actual Budget 26.12.0 imports the [issuer CSV](../card-register-csv.json) into a credit account. Its transfer engine records the confirmed payment against checking. Run `node examples/benchmarks/actual/card-csv.cjs` with that API installed to reproduce [the observed balances](actual/card-csv-observed.json). The offline verifier checks the signed card and checking balances after the charge, refund and payment separately.

### Same-security stock splits

With the GnuCash 5.10 Python bindings, run `/usr/bin/python3 examples/benchmarks/gnucash/stock-splits.py` to regenerate `gnucash/splits-observed.json`. The native ledger assigns two purchases of the same stock to individual GnuCash lots and marks zero-value split entries for each lot. Read each lot's quantity and cumulative purchase basis after a 2-for-1 or 1-for-2 adjustment. Both retain $820 cash and $1,000 total value at the mechanically adjusted price. The verifier compares the observed PlanFi statements and exercises a subsequent specific-lot sale. [GnuCash guide](https://www.gnucash.org/docs/v5/C/gnucash-guide/invest-splitsnmergers1.html#invest-simplesplit)

### Identical purchases and original bank CSVs

With `@actual-app/api` 26.12.0, run `node examples/benchmarks/actual/reviewed-csv.cjs` on the supplied pair of original CSVs. Two $10 purchases reduce checking from $1,000 to $980. The second import repeats one purchase and adds a $4 refund. The pinned register closes at $984 with three entries. Actual reconciles its own import. PlanFi’s benchmark supplies the household's independent receipt decisions. This comparison checks cash and posting counts. [Actual Budget imports](https://actualbudget.org/docs/transactions/importing/)

The same GnuCash 5.10 and libofx replay reads the native negative `INT`, `FEE` and `SRVCHG` records in [the issuer charges fixture](../card-finance-charges.json). Its expense accounts record $18.09 of card charges separately from $100.00 of net groceries. The $80 checking payment leaves a signed card balance of −$38.09.

### Dated brokerage sales

The [public CLI walkthrough](../../docs/walkthroughs/brokerage-holding-period.md) sells ten shares with $800 basis for $1,000 in each of two separate households. The same $200 gain is short on the anniversary and long the following day. At $100,000 ordinary taxable income for a single filer, the federal estimate changes from $44 to $30. The offline verifier exercises both receipts, the proposal, settled USD and a replay. The federal reference job uses PSL Tax-Calculator 6.8.5's 2026 policy, three filing units (no gain, short gain or long gain) and regular federal tax differences. At $30,000 taxable income the neighboring differences are $24 and $0. [IRS Topic 409](https://www.irs.gov/taxtopics/tc409) · [IRS 2026 rates](https://www.irs.gov/pub/irs-drop/rp-25-32.pdf)

Actual Budget 26.12.0's native `getScheduleDates` expands a monthly last-day recurrence in [three weekend modes](actual/next-weekday-observed.json). Run `node examples/benchmarks/actual/next-weekday.cjs` with that API version installed. The offline benchmark checks PlanFi's posting dates and first $800 reserve breach against the observed schedule, including January and February debits settling in the following month.

### Credited brokerage cash interest

Run `/usr/bin/python3 examples/benchmarks/gnucash/sweep-interest.py` with GnuCash 5.10 Python bindings to regenerate `gnucash/interest-observed.json`. Separate, balanced entries debit the cash account and credit the owner's equity or bank interest income. A $4.17 owner deposit on $1,000 and $4.17 bank interest close at the same $1,004.17, yet only interest produces investment gain. A $20 contribution plus $4.17 interest yields $1,024.17. The offline verifier posts each case through PlanFi and compares all four balances. [Portfolio Performance interest](https://help.portfolio-performance.info/en/reference/transaction/interest/) · [IRS Topic 403](https://www.irs.gov/taxtopics/tc403)

### Partial early Roth IRA exceptions

The pinned RetireGolden engine (2e0955c0, `rothBasis.ts`) prices $6,000 of all-earnings early withdrawals at $600 additional tax; its API has no qualified-expense input. Reproduce its unchanged control with `RETIREGOLDEN_ROTH=/path/to/bundled-rothBasis.mjs node examples/benchmarks/retiregolden/roth-exceptions.mjs`. Public forecasts match that control with no election. With $4,000 of documented education or first-home relief they charge $200 additional tax. A seasoned home also reduces taxable earnings to $2,000. The federal reference job prices those earnings independently in Tax-Calculator. Exception eligibility and character come from Forms 5329 and 8606, recorded in the decision bench.

### Annual Roth distribution ordering

The annual Roth fixture compares $100, $40 and $0 of December conversion principal against an earlier $100 withdrawal. Publication 590-B chapter 2 and Form 8606 Part III give the ordering. The 10% additional tax totals $10 on each unexcepted distribution, including recapture under Form 5329. The executable checks monthly cash, account credit and prefix agreement; PSL Tax-Calculator 6.8.5 separately checks federal tax and AGI using the resulting annual taxable income and additional tax. PSL does not allocate the owner's basis. [IRS ordering rules](https://www.irs.gov/publications/p590b#en_US_2025_publink100089892)

### Brokerage cash allocation

GnuCash 5.10 marked synthetic brokerage books at $100, $110 and $121 per share, with no trading after the initial purchase. Each book also held $1,700 in a separate checking account. The native price database revalued 0, 60 and 100 shares. At the first close the three brokerage totals were $10,000, $10,600 and $11,000. The mixed portfolio reached $11,260 at the second close. The calculation uses GnuCash historical quote valuations to check the equivalent PlanFi growth assumptions. With GnuCash’s Python bindings installed, run `python3 gnucash/brokerage-allocation.py` from this directory to reproduce `gnucash/allocation-observed.json`.

### Historical spending in a retirement estimate

Actual Budget 26.12.0 reports $600 and $450 net grocery spending in January and February and $950 closing cash after a $1,000 roof repair. Run `node actual/retirement-spending.cjs` from this directory with the pinned package installed or via `ACTUAL_API`. The source-backed PlanFi household instruction annualizes the selected complete calendar months. The package checks Actual's observed ledger amounts and tests the $6,300 annual assumption separately. [Actual Crossover Point](https://actualbudget.org/docs/reports/#crossover-point)

### Two spouse-owned HSAs

A synthetic couple compares equal and agreed family HSA allocations using the IRS Form 8889 lines 3/6/7 monthly method and Rev. Proc. 2025-19. Their $100,000 cash closes at $91,250 for $8,750 in employee deposits. Two personal catch-ups take cash to $89,250. An employer-funded $1,000 in place of an employee deposit raises ending cash by $1,000. The peer script runs the distributed HSA comparison. PSL Tax-Calculator 6.8.5 separately prices $80,000 of taxable wages and $8,750 of excluded employer contributions against $88,750 of taxable wages at $5,240 and $6,290 of 2026 joint regular tax. HSA eligibility and monthly ceilings are derived independently from IRS rules.

For a dated category target, run `node examples/benchmarks/actual/dated-target.cjs` with the same Actual API. Actual 26.12.0's inclusive June template and PlanFi's exclusive July 1 deadline each require $266.67 in April from a $200 opening roof balance. Both leave $175 available after rent. After assigning $175, both require $312.50 in May. The independent PlanFi conformance cases additionally cover exact cents, shorter deadlines and an already funded envelope.

### In-kind brokerage deliveries

The GnuCash 5.10 ledger moves shares between two securities accounts by posting paired balances at the original allocated basis. GnuCash independently verifies balanced transactions and values each remaining position at the common market quote. `gnucash/lot-transfer.py` reproduces `gnucash/lot-transfer-observed.json` with the native Python bindings. In the fractional case, 1.111111 of 3.333333 shares carry $33.67 of the original $101.01 basis, leaving $67.34. Both accounts retain their cash and the household recognizes zero gain on the move. This is an accounting comparison with specified U.S. basis allocation, rather than an independent tax engine deciding the basis.

### Reserve-aware investable surplus

Actual Budget 26.12.0 tracks $1,400 closing cash, $200 still reserved for a roof and $0 remaining on an already-funded $1,100 rent bill. That leaves $1,200 free to budget. Run `node actual/investable-surplus.cjs` with the pinned package installed or supplied via `ACTUAL_API`. Separately, the synthetic household elects a $1,000 additional unassigned reserve and invests 50% of the difference, leading to a $100 quote. The PlanFi comparison also changes the bill, horizon, and assignment date. [Actual envelope budgeting](https://actualbudget.org/docs/getting-started/envelope-budgeting/)

### Inherited taxable stock

The public comparison uses identical dates, proceeds and documented basis. Ten shares acquired February 1 and sold March 1 for $1,100 with $1,000 basis have $100 gain. IRC 1223(9) makes eligible inherited property long-term. Ordinary purchased shares use the observed trade dates. PSL Tax-Calculator 6.8.5 prices the resulting $100 long- and short-term gain at $15 and $22 with $100,000 single ordinary taxable income. Tax-Calculator prices the characters determined using IRS guidance. [IRS Publication 550](https://www.irs.gov/publications/p550) · [IRS Publication 551](https://www.irs.gov/publications/p551)

For reimbursable checking expenses, GnuCash 5.10 posts a trip to a receivable and a personal expense. Its bank, receivable and expense account balances are captured before and after a write-off in `gnucash/reimbursements-observed.json`. Run `python3 examples/benchmarks/gnucash/reimbursements.py` with the GnuCash 5.10 Python bindings and XML backend to reproduce the independent observations. PlanFi maps the same bank evidence to a dated claim and compares all six balances. [GnuCash receivable accounts](https://wiki.gnucash.org/docs/C/gnucash-guide/accts-oa5.html)

### Qualified designated Roth income

Tax-Calculator 6.8.5 prices the 2026 federal liability for a single age-75 taxpayer with $60,000 taxable interest. To reproduce the external comparison run `python3 taxcalc/workplace-roth.py` with that version installed. Baseline tax is $4,054. A $500 qualified Roth payout leaves that unchanged. A $500 or $1,000 taxable workplace distribution raises it by $60 or $120. PlanFi independently derives the required amount from the prior December pre-tax balance. Tax-Calculator takes the taxable classification as an input.

Run `node examples/benchmarks/actual/monthly-spending-plan.cjs` with the same Actual API to check monthly net spending and envelope funding. Actual 26.12.0 reports $390 spent and a $65 deficit for the grocery example. A separate $400 household spending limit leaves $10 under target. PlanFi stores that limit for the specific month, with separate controls for edits, clearing it, and a $0 target.

### Designated Roth cash paid to a participant or beneficiary

Run `python3 examples/benchmarks/taxcalc/workplace-payouts.py` with Tax-Calculator 6.8.5. Its 2026 returns have one 50-year-old filer, $60,000 of taxable interest and a standard deduction. With $8,000 basis in a $10,000 plan, a $1,000 nonqualified cash distribution carries $200 of taxable pension income. Regular tax rises from $5,020 to $5,044 for either recipient. The early participant owes $20 of additional tax. A beneficiary receiving a qualified payout owes the original $5,020. The peer accepts the independently determined taxable pension and Form 5329 amounts as inputs. The public PlanFi forecast computes them from the account and its history, and the comparison checks regular tax, total tax and the cash left after settlement. [IRS Notice 2026-13, designated Roth payments](https://www.irs.gov/irb/2026-06_IRB)

The dated-receipt comparison enters a $10,000 plan interest with $8,000 remaining basis in June. A change of title contributes no pension income to the individual federal reference. When the administrator pays a $250 death-year remainder in December, $50 of earnings raises federal tax by $6. The two actual PlanFi forecasts compare the pre-receipt balance, receipt-month cash and asset, taxable pension, settled household cash and federal liability to those returns. The trust register uses its documented payer and rate, separately from this individual comparison. [Treasury retirement distribution regulations](https://www.govinfo.gov/content/pkg/CFR-2025-title26-vol6/xhtml/CFR-2025-title26-vol6-sec1-401a9-5.html)

### Which checking account can fund an investment?

Run `node examples/benchmarks/actual/funding-window.cjs` with `@actual-app/api` 26.12.0 installed, or set `ACTUAL_API` to its absolute package path. Each test ledger opens with $1,200 checking and $1,300 savings. Actual supplies the payment dates for a $1,100 rent schedule and a $600 transfer schedule. The script posts those occurrences using Actual’s transfer payee, then reads all 31 closing balances in each account for each calendar. The pinned file records the change points.

With a January 4 transfer, checking closes at $700 after January 5 rent. With a January 7 transfer, checking first falls to $100. Both calendars end with $1,400 combined cash. The peer verifier compares PlanFi’s account and household closes to Actual’s observations, then applies the household’s $1,000 combined reserve, $100 checking floor and 50% share. Its $200 target is safe starting January 1 in the first calendar and January 7 in the second. [Actual Balance Forecast](https://actualbudget.org/docs/experimental/balance-forecast-report/)

### Annual spending choices and a monthly cash floor

Run `python examples/benchmarks/owl/spending-choices.py --output /tmp/planfi-owl-spending.json` with the pinned Owl environment above to reproduce the [recorded solver output](owl/spending-choices-observed.json). The two-year household starts with $16,000 in taxable cash, earns no return or income and spends the same amount in each year. Owl’s HiGHS solver found $6,000, $3,000 and $0 of annual spending for terminal bequests of $4,000, $10,000 and $16,000. The offline verifier compares each winning choice and both annual cash closes to the saved solver output. Since cash only declines in this case, the terminal bequest also satisfies the household’s monthly floor. [Owl 2026.11.19](https://pypi.org/project/owlplanner/2026.11.19/)

A separate PlanFi conformance case pays $1,000 from a qualified designated Roth account in month 24. Spending $6,000 per year closes at $4,000 but leaves only $3,500 in month 23. Spending $5,700 per year keeps at least $4,075 available through the same horizon. These monthly results come from the dated payment ledger. [Policy and timing fixtures](../financial-cases/planning-conformance.json)

### Competing dated envelope targets

Run `node examples/benchmarks/actual/envelope-priorities.cjs` with `ACTUAL_API` pointing to the pinned 26.12.0 package. Actual's native template handler uses priorities 1 and 2 to allocate $175 between insurance and roof, with the rent envelope already funded. It assigns $120 and $55 with insurance first. Reversing the priorities gives the roof $175 and insurance $0. The PlanFi verifier compares both item amounts and each remaining balance to these [observed cents](actual/envelope-priorities-observed.json). [Actual template priorities](https://actualbudget.org/docs/experimental/goal-templates/#template-priorities)

Run `/usr/bin/python3 examples/benchmarks/gnucash/native-currency.py` with GnuCash 5.10's bindings to regenerate `gnucash/native-currency-observed.json`. Actual GnuCash accounts hold €100 and $10. Its price database contains both dated USD-per-EUR quotes before historical lookup. USD household value is $120 in January, $130 in February. A separate €0.01 position at 1.50 USD/EUR rounds to $0.02. PlanFi's missing-quote and native-zero cases are household evidence controls. [GnuCash multiple currencies](https://www.gnucash.org/docs/v5/C/gnucash-guide/chapter_currency.html)

### Selected survivor debt and available savings

The published DIME example includes $25,000 of debt in addition to a $250,000 mortgage, ten years of $80,000 income, and $50,000 of education. With $100,000 of existing coverage and $20,000 cash available, additional coverage is $1,005,000. The synthetic PlanFi plan identifies the joint auto debt and also includes a separate business loan that the survivor leaves outstanding. The verifier checks the selected and unselected balances and a change in available savings. These amounts reproduce a published numerical example. The FTC describes the circumstances in which another person may have responsibility for debts. The household supplies its own election. [DIME example](https://www.financialtalkshow.com/calculators/insurance/life-insurance-needs/) · [FTC guidance](https://consumer.ftc.gov/articles/debts-and-deceased-relatives)

### Borrower-paid mortgage insurance

[mortgage-js 0.1.2 at 9411f29](https://github.com/tommymcglynn/mortgage-js/blob/9411f29f106b89815fd15b3500d70cfb58e9042f/index.js) produced the [pinned native observations](mortgagejs/pmi-observed.json). Reproduce with `node examples/benchmarks/mortgagejs/pmi-observe.cjs /absolute/path/to/mortgage-js/index.js`. Calculator.net's public mortgage form independently returned $899.27 P&I and $81 insurance for a $100,000 house, 19% down, ten years at 6%, $972 annual PMI and zero other costs. Setting PMI to zero returned $899.27. mortgage-js rounds P&I upward, so the $80,000 loan control differs by one cent ($888.17 versus $888.16). NerdWallet's separate $300,000 example at annual rates 0.46% and 1.50% yields $115 and $375 a month. Use the actual quote. The peer first-payment checks do not establish US cancellation law. The conformance suite tests the contractual 78% schedule and confirmed cancellation independently. [Calculator.net](https://www.calculator.net/mortgage-calculator.html) · [NerdWallet](https://www.nerdwallet.com/mortgages/calculators/pmi) · [CFPB](https://www.consumerfinance.gov/ask-cfpb/when-can-i-remove-private-mortgage-insurance-pmi-from-my-loan-en-202/)

### Portfolio Performance benchmark closes

The checked-in observations came from the Portfolio Performance 0.90.0 Java engine. The harness creates real accounts, a portfolio, securities, price history, buys, fees, deposits and cash dividend entries. It calls the peer’s `PerformanceIndex.forClient` and `PerformanceIndex.forSecurity`, then records the difference of the two native cumulative returns in percentage points. [Official release](https://github.com/portfolio-performance/portfolio/releases/tag/0.90.0) · [Peer calculation](https://github.com/portfolio-performance/portfolio/blob/0.90.0/name.abuchen.portfolio/src/name/abuchen/portfolio/snapshot/PerformanceIndex.java)

Ten shares bought at 15 close at 15.05, with the previous close at 15.21. A 3 fee changes the difference to the price series from +1.385 to −0.582 points. A household retaining a 2 dividend on a share worth 98 finishes with 100 from an initial 100. That produces +2 points against the price series and zero against a flat total-return index. With a 100→110→99 share-price path and no distributions, a July deposit of 0 or 990 invested at 110 leaves both cumulative returns at −1%. All dates, levels and nominal USD amounts match the corresponding PlanFi examples. [Published fee example](https://help.portfolio-performance.info/en/how-to/benchmarking/)

To regenerate the six observed rows, unpack the official Linux x86_64 distribution and set `PP_HOME` to its directory containing `plugins`. The 0.90.0 distribution used here has SHA-256 `129e22a16124e25c1f92318692ec8cbc9d310d00f59327378801ccb018baf6da`. The installed Java runtime must support source-file launch (Java 21 was used).

```sh
java --class-path "$PP_HOME/plugins/*" examples/benchmarks/portfolio-performance/PortfolioBenchmarkPeer.java > /tmp/planfi-portfolio-performance.jsonl
diff -u examples/benchmarks/portfolio-performance/observed.jsonl /tmp/planfi-portfolio-performance.jsonl
python3 examples/benchmarks/verify.py ./planfi
```

### Equal-weight retirement path severity

`python3 examples/benchmarks/owl/explicit-paths.py` in the pinned Owl 2026.11.19 environment reproduces the sequence of annual vector identities drawn by IID and moving-block sampling with seed 2026. The offline verifier uses the two orders to form twelve two-month stresses. It assigns a synthetic −20% shock to row ID 1973 and +25% to row ID 1974. These shocks are household inputs; the peer supplies the ordering. Independent decimal ledgers calculate each month's available money, amount paid and unpaid dollars, then check PlanFi's per-path results and both mean denominators. [Owl sampling model](https://github.com/mdlacasse/Owl/blob/main/src/owlplanner/rate_models/historical_bootstrap.md)

The 529 direct-transfer example compares four dated decisions against 26 USC
§529(c)(3)(E). The adjacent native reference covers investment growth after
the allowed transfers. Reproduce its observations with
`python -m pip install numpy-financial==1.0.0` and
`python examples/benchmarks/numpyfinancial/529-growth.py`. Future transfers
use the selected year's IRA limits and constant earnings.
[Statute](https://uscode.house.gov/us/usc/119-124/t26/s529/)
· [Vanguard consumer guidance](https://investor.vanguard.com/investor-resources-education/education-college-savings/529-roth-rollover)
· [numpy-financial future value](https://numpy.org/numpy-financial/latest/fv.html)

Fidelity also publishes Carol’s $30,000 account with four $7,500 transfers at
a fixed IRA limit and no investment growth during the transfers. The
conformance suite reproduces the four-year $30,000 result at the same assumed
limit. Its later $480,680 illustration uses a second growth phase, which this
comparison excludes. [Published Fidelity example](https://www.fidelity.com/learning-center/personal-finance/529-rollover-to-roth)

### Married Social Security claiming

In the pinned Owl environment above, run the command below with the downloaded Owl 2026.11.19 wheel. The script checks its SHA-256 and prints observations from Owl's annual benefits function. The offline verifier reads these observations and compares monthly payments during full calendar years with unchanged entitlements.

```sh
python examples/benchmarks/owl/social-security-claiming.py /path/to/owlplanner-2026.11.19-py3-none-any.whl
```

For the 70/62 pair, Owl reports $1,143,720 in lifetime cash. Owl starts checks in arrears and treats 2044 as a full survivor payment year. PlanFi's entitlement-month ledger includes one additional $700 own payment, one $3,720 own payment and one $500 spousal excess, totaling $1,148,640. For 70/66, Owl retains fractional-dollar rates. PlanFi pays the rounded components of B's own and excess awards separately. [Pinned Owl wheel](https://pypi.org/project/owlplanner/2026.11.19/) · [SSA benefit rounding](https://secure.ssa.gov/poms.nsf/lnx/0300601020)
