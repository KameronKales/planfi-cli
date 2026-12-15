# PlanFi Budget

Budget is a local cash-flow planner. It schedules income and bills, projects cash by posting date, tracks cards and statements, reconciles month-end balances and explains changes to a forecast. SQLite is compiled into the Go binary.

## Start with the binary

These commands assume PlanFi is on your PATH. From an extracted ZIP, use `./planfi` on macOS or Linux and `.\planfi.exe` in PowerShell. [First session](README.md)

```sh
planfi budget
```

Enter the opening cash balance and its date. Add income and bills from the menu, then select a month to see projected closing cash. For a completed month, choose **Confirm selected month-end** and enter the actual closing cash. The report shows the original projection, confirmed balance and signed variance. You can correct that month by choosing the same action again. The prompts accept dollars and cents. Reopen the binary to resume. Budget and Invest share the selected household store. The default is a private SQLite file. Run `planfi data list` to inspect it. Use `planfi budget -db another.sqlite` to open a separate database. The [storage guide](storage.md) explains upgrades and backups.

## Build a daily cash calendar

Run `planfi budget example cash-calendar | planfi --json ops project-cash-calendar` to see which days go below a reserve. A saved household exposes the same daily contract through `budget-calendar`. [Work through a paycheck and rent](cash-calendar.md)

## Work from the command line

```sh
planfi budget help
planfi budget help save-entry
planfi budget list-plan
echo '{"month":"2030-01"}' | planfi budget month-calendar -
echo '{"through":"2030-06-30"}' | planfi budget forecast-cash -
```

The command interface accepts a JSON file or `-` for standard input. Results are JSON and failed commands exit nonzero. JSON amounts are **integer USD cents**. Dates use YYYY-MM-DD and months use YYYY-MM. Relative forecasts use your local calendar. To try a separate sample budget, run these commands in a writable directory.

```sh
echo '{"as_of":"2030-01-01","cash_cents":100000}' | planfi budget -db demo.sqlite set-starting-cash -
echo '{"id":"rent","name":"Rent","kind":"expense","amount_cents":40000,"frequency":"monthly","start_date":"2030-01-05"}' | planfi budget -db demo.sqlite save-entry -
echo '{"through":"2030-01-31"}' | planfi budget -db demo.sqlite forecast-cash -
```

The sample closes January with 60,000 cents. Specify `-db` before the command each time to work on the same alternate database.

| Task | Commands |
| --- | --- |
| Set up and edit | `set-starting-cash`, `list-plan`, `save-entry`, `remove-entry`, `set-bill-override` |
| Plan card payments | `save-card`, `save-card-statement`, `set-card-allowance` |
| Review cash flow | `month-calendar`, `monthly-overview`, `year-calendar`, `forecast-cash` |
| Compare and reconcile | `what-if-cash`, `compare-months`, `confirm-month-end`, `forecast-history` |

Use `planfi budget help COMMAND` to see input fields. Updates use the current record revision returned by `list-plan`. A one-month bill override leaves the base schedule intact. Booking a card statement replaces that payment month's estimate. What-if changes are temporary. Month-end reconciliation preserves the original projection and carries actual closing cash into the following month.

For a comma-delimited bank export, [map the date, payee, USD and transaction reference columns](operations-budget.md#map-a-bank-csv-to-posted-transactions) and preview the rows before applying them. When the bank omits its transaction IDs, [review the original rows and possible overlaps](operations-budget.md#import-an-original-csv-without-transaction-ids) before assigning a durable reference.

Use [bank statement reconciliation](bank-reconciliation.md) to check one deposit account against the bank and preserve its cleared transactions.

Read the [account guide](accounts.md) to reconcile a brokerage statement or record a dated cash transfer.

[Reconcile credit-card purchases, refunds and checking payments](card-register.md) to see checking cash, card debt and net spending together.

For future bank imports, [create a reusable merchant category rule](merchant-rules.md).

To find how much today's paycheck can cover toward a dated bill, [quote monthly funding for an envelope](operations-budget.md#plan-monthly-funding-before-an-envelope-deadline).

### Check when card statements close

Use `ops save-card` (Go: `Household.SaveCard`) to create or revise a card's monthly closing and payment schedule, and `ops save-card-statement` (Go: `Household.SaveCardStatement`) to book or update a full statement total in typed USD. Both reuse the same saved card identity, payment-month resolution, optimistic revision checks, and booked statement dates as the legacy `budget save-card` and `budget save-card-statement` commands. A booked statement replaces its payment-month estimate once, accepts an explicit `$0.00` total, preserves booked close and payment dates on later edits, and debits cash on the payment date rather than on statement close.

Use `ops upcoming-card-statements` to find out when to check each issuer for a statement covering the selected payment month. Results are ordered by statement close date, then card ID. Every saved card appears, including cards without an estimate. A booked total of zero sets `statementEntered` to true. If a schedule changes, booked cycles keep their original dates.

Run `planfi guide example upcoming-card-statements` for the [synthetic January 2031 walkthrough](walkthroughs/upcoming-card-statements.md), or see the [typed card schedule and statement reference](operations-budget.md#manage-card-schedules-and-statements). Use `budget-calendar` to see how the payment affects cash and reserves.

For a brokerage sweep, run `planfi guide example sweep-quote-limits` to compare cash above the operating reserve, cash left after earmarks, and the limit on the account that pays for the sweep. To run a complete month-end sweep review that automatically advances the quote date to the next open month after `reconcile-month`, surfaces missing destination/funding inputs and outstanding statements, and pairs with `planfi invest transfer -from budget -to brokerage`, run `planfi guide example month-end-sweep-review` ([month-end sweep review reference](operations-budget.md#review-a-month-end-brokerage-sweep)).

### Track an expense someone else owes you

A $300 trip can cost the family $60 while an employer owes $240. Import the checking debit and a later $150 credit through the bank statement workflow. The claim register links those observed rows by their destination and original FITID. At the February close it shows $850 in checking, $90 owed, and $60 of household cost. A $90 denial raises that cost to $150 and leaves the cash balance at $850. An actual final $90 payment brings checking to $940.

Use `ops save-reimbursement-claim` with a stable claim ID, payer, purchase reference, claimedAmount, and revision 0. Supply the saved revision when editing the full claim. Repayments each select one positive checking posting and the credited USD amount. A write-off records its own ID, date and amount. Use `ops reimbursement-claims` with a date and optional claimIds or payer to review the close. The register measures economic cost separately from the underlying cash category postings. A split allocation on the purchase and matching refund allocations on the credits preserve the category history.

The operation accepts imported ordinary checking transactions, including reviewed CSV and OFX. One expense can back one active claim. Explicitly allocate each reimbursement credit up to its posted amount across claims. Apply merchant refunds to the household's or the payer's share according to the actual agreement: review the purchase and revised claim, and include only credits that settle the payer's obligation. Automated matching, tax treatment and future receipt dates are outside this register. A changed bank posting marks its claims for review. Inspect the current bank evidence and resave using the claim revision, or void an erroneous claim by passing `void: true` and the saved claim with its current revision. A voided claim leaves the actual cash postings in place. A register's `reviewedOutstanding` excludes unresolved claims.

Run `./planfi guide example reimbursement-claims` for both settlements, the dated Invest selection and the original receipt replay.

To compare a grocery cap with purchases and refunds while tracking cash separately, [review a monthly category spending target](operations-budget.md#compare-monthly-spending-with-a-category-target).

## When can I move money from checking to my brokerage?

Rent of $1,100 comes out of checking on January 5. Checking starts the month with $1,200, savings holds $1,300, and you want to keep at least $100 in checking. Across both accounts, your policy keeps $1,000 unassigned and allows you to invest half of anything above it. After rent the household has $1,400, giving a $200 household limit.

| Timing of the savings transfer | Checking low through January 31 | Brokerage transfer available January 1 | First feasible target date |
| --- | ---: | ---: | --- |
| $600 reaches checking January 4 | $700 | $200 | January 1 for $200 |
| $600 reaches checking January 7 | $100 | $0 | January 7 for $200 |
| $125 reaches checking January 4 | $225 | $125 | January 1 for $125 |
| $600 reaches checking January 7, then $550 goes back to savings January 20 | $100 | $0 | No date through January 31 for $200 |

Transfer dates in the last column are alternatives for **one** proposed brokerage deposit. A date qualifies only when every remaining day through the stated horizon still respects the constraints. In the last row checking temporarily reaches $700 on January 7, but would fall to $150 after the later return. A $200 brokerage transfer would breach the $100 checking floor. The household share applies once. When checking has $125 available the household can use all $125 under its $200 limit.

Run the example with a source build that exposes `fundingSource` in `ops schema investable-surplus`. It creates a temporary household, compares the four schedules and checks the saved records afterward. The quote uses end-of-day balances. Check your bank's posting order and holds if an intraday overdraft is possible.

```sh
./planfi guide example brokerage-funding-window
```

[Funding source fields and quote results](operations-budget.md#investable-surplus-funding-source)

When several bills compete for one paycheck, [compare dated targets in priority order](operations-budget.md#split-available-cash-across-dated-targets). Preview both orders before assigning any money.
