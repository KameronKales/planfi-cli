# Account balances, statements and transfers

To list household accounts by owner or custodian, see [Where are our investment accounts held?](invest-brokerage.md#where-are-our-investment-accounts-held).

Each Invest scenario tracks brokerage assets as investments with share counts plus the remaining brokerage balance in dollars. Checking and savings outside the brokerage form a separate cash account. Run `planfi invest accounts` to see which app supplies cash, the current value of tracked shares, the remaining brokerage balance and the most recent statement used.

## Enter a brokerage statement

Start `planfi invest`. At the brokerage prompt, enter a dollar amount if you know the value **excluding** separately tracked shares. Type `statement` if you have an all-in statement. The guided flow accepts a closing date and the tickers, share counts and prices included in that total. Run `planfi invest accounts setup` to reconcile an existing scenario.

For example, a $1,000 statement includes ten shares priced at $40. Enter $1,000 as the statement and list those shares. PlanFi assigns $400 to tracked shares and $600 to the remaining brokerage investments. With $5,000 in checking and savings, these accounts contribute $6,000 to opening net worth.

For repeatable input, save this array in `holdings.json`.

```json
[{"ticker":"DEMO","shares":10,"price":40}]
```

```sh
planfi invest accounts -statement 1000 -as-of 2024-01-31 -holdings holdings.json
planfi invest accounts
```

Amounts and prices are US dollars. Omit `-holdings` to retain the scenario’s share counts. Omit a price only when a quote dated the statement day is already saved. Use a holdings file containing `[]` to clear tracked shares and make the entire statement the remaining balance. PlanFi rejects holdings whose marked value exceeds the all-in total. It stores the dated share counts, prices and reconciliation in SQLite. Enter another statement for the same closing date to correct it. Different closing dates retain separate observations.

The account report values holdings using the most recent saved quotes. They can differ from historical statement prices. A newer market quote stays available when you reconcile an older statement. Share counts and the remaining balance in an existing plan keep their original meaning until you choose to reconcile.

## Move cash to brokerage

Choose the scenario that owns the brokerage account. Independent Invest scenarios use `cash` for outside checking and savings. Use a stable ID for each actual transfer, the date it posted, and the amount in dollars.

```sh
planfi invest transfer -id deposit-001 -on 2024-02-02 -from cash -to brokerage -amount 500
planfi invest transfer -list
```

The example above reduces checking from $5,000 to $4,500 and increases the brokerage from $1,000 to $1,500. The $6,000 total stays the same. The brokerage side changes the remaining balance. Tracked shares stay constant. To track shares purchased with that money, reconcile the next brokerage statement with the updated share counts.

Both legs and the transfer ID are saved together. Retrying an identical ID returns `already_posted: true`. Reusing that ID with different terms fails. To reverse the example, use a new ID and swap the accounts.

```sh
planfi invest transfer -id reverse-001 -on 2024-02-03 -from brokerage -to cash -amount 500
```

Enter postings in chronological order. A closing statement or dated independent cash observation already covers its closing day. Post subsequent transfers on later dates. Withdrawals require enough available cash or unitemized brokerage value. For another scenario, pass `-plan ID` to the accounts and transfer commands. Scenarios model alternative household plans. Their balances should be read separately.

## Use Budget checking

Use this mode when Budget supplies the cash side of the transfer. After setting up Budget’s opening cash, link an open projected month that includes the transfer date.

```sh
planfi invest use-budget-cash -link -month 2024-02
planfi invest transfer -id checking-deposit -on 2024-02-02 -from budget -to brokerage -amount 500
printf '%s\n' '{"month":"2024-02"}' | planfi budget monthly-overview -
```

The posting reduces Budget cash by $500 and increases the selected scenario’s brokerage by $500. Budget records the cash change in `net_transfer_cents`, separately from income and expenses. The month calendar identifies the posting by ID. It changes the shared household Budget wherever that month is used. An Invest scenario that only copied a Budget balance continues to own independent cash and uses `cash` for transfers.

Use a projected month after the most recently reconciled Budget month. Transfers into a closed month would change a balance that has already been confirmed. The independent assumption is retained beneath a live link. Run `planfi invest use-budget-cash -unlink` to resume that assumption.

## Rebalance the accounts on your statements

Use `planfi invest accounts rebalance REQUEST.json` to preview a target allocation from saved holdings. Select the accounts by ID and, when a particular snapshot matters, include their expected revisions. All statements must share a date. The preview returns every source statement together with its itemized and unitemized values.

Classify each holding once when saving it using `assetClass` (us_equity, intl_equity, bonds, reit, cash or other). For a taxable brokerage lot, enter its dollar `costBasis` and `term` (short or long). Enter known replacement purchase dates under `recentPurchaseDates` when the wash-sale assumption applies. The specialist estimates federal taxes from the supplied filing status, ordinary taxable income and optional MAGI. The worked example uses the 2026 edition, no deposits or fees and a five-percentage-point band.

The [sample household](../examples/rebalance-inventory.json) has $8,000 in IRA equities and $2,000 in taxable bonds. Save the two accounts and preview their 50/50 target from the repository root.

```sh
jq -c '.accounts[] | {account: .}' examples/rebalance-inventory.json | while read -r account; do
  printf '%s\n' "$account" | planfi --db example.sqlite --json ops save-investment-account
done
jq '.preview' examples/rebalance-inventory.json | planfi --db example.sqlite invest accounts rebalance -
```

The result shows 80% equities and 20% bonds. Both the $3,000 sale and the $3,000 bond purchase belong to the IRA. Estimated tax is $0. The operation is read-only. A missing balance, residual, class or taxable lot detail returns the sources and a list of missing information. Brokerage, pretax 401(k), traditional IRA and Roth IRA follow the existing rebalancer's tax assumptions. Proposed trades use its whole-dollar convention.
