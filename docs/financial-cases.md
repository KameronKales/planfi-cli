# Check six financial calculations

Each case includes the synthetic input, posting order, expected result and command. From a checkout or extracted binary archive, use the path to your own executable. With Python 3 installed you can check every result in one run. Python is optional for running each PlanFi command individually.

```sh
python3 examples/financial-cases/verify.py ./planfi
```

On Windows, run `py -3 examples/financial-cases/verify.py .\planfi.exe`. Put PlanFi on PATH for the commands below. The retirement-and-car case also runs directly from the binary in any directory. For commands with fixture filenames, change into `examples/financial-cases`. All figures are USD. Each plan file works with both forecast commands. For example, `planfi --json ops forecast < car.json` returns the same opening and month-12 net worth as the detailed Invest report below. The debt calculator, standalone backtest and market history files use their respective command formats. The examples use flat returns and zero inflation except where specified. Expected values were derived separately from the implementation. They cover these inputs and timing assumptions.

## Verify a financial decision against its rules

From the checkout or a release ZIP containing the suite, run:

```sh
python3 examples/financial-cases/check_conformance.py ./planfi --report evidence.json
```

Each case uses a fresh temporary household. The report identifies the executable by version and SHA-256, names the rule edition, and identifies mismatches by result field. A supported mismatch exits nonzero. The suite reports unsupported elections separately. It also verifies that a calendar with missing opening cash reports unknown balances. An insufficient-input result is counted separately from a fully determined answer.

The fixtures cover wash-sale timing and IRA basis, a household's inclusive allocation bands, the federal tax on a long-term gain, the Uniform Lifetime Table, and end-of-day cash settlement. The tax cases compare with independent Tax-Calculator outputs for the same synthetic filing units. The first-RMD cases compare January payment with deferral to April 1. They check the intervening December balance, both annual obligations, payment dates and incremental federal tax across a bracket boundary. [Run the RMD example](invest.md#defer-the-first-distribution-until-april-1)

Contributor CI runs the suite, intentionally corrupts a temporary expectation to prove the gate fails, and verifies the gain cases and the first-RMD bracket crossing with PSL Tax-Calculator 6.8.5. To reproduce the independent comparison in a checkout, install `taxcalc==6.8.5` in a disposable Python environment and run `python scripts/check-taxcalc-reference.py`. For the RMD comparison, both engines hold 2026 rules fixed and use the base standard deduction only. The reference excludes the additional aged standard deduction and senior deduction to isolate the modeled bracket calculation. The CLI bench and packaged smoke tests need only Python's standard library. All case inputs and authorities are in [the versioned fixtures](../examples/financial-cases/planning-conformance.json).

## 1. A down payment buys equity

**Input.** A household has $2,000 in brokerage and buys a $20,000 car at the end of month 12. It uses all $2,000 as the down payment. Its five-year loan has a 6% APR and the first installment falls in month 13.

**Arithmetic.** The household exchanges $2,000 of cash for $2,000 of vehicle equity. At closing the car is worth $20,000, the outstanding principal is $18,000 and brokerage is $0. Net worth is $2,000.

```sh
planfi invest forecast -monthly -months 12 car.json
```

## 2. Spending takes priority over an optional purchase

**Input.** A retiree has $1,200 in brokerage, needs $100 a month and wants a $100 boat at the end of month 12.

**Arithmetic.** After eleven withdrawals, $100 remains. The twelfth clears before the purchase is evaluated. All twelve months are funded. The closing brokerage balance and boat value are both $0.

```sh
planfi invest compare -decision boat.json boat.json
planfi invest forecast -monthly -months 12 boat.json
```

## 3. A freed minimum payment retires a second debt

**Input.** Loan A has a $1,000 balance and a $1,000 minimum at zero interest. Loan B starts at $100, has a 12% nominal APR and a $0 minimum. Each month, interest accrues before payments.

**Arithmetic.** Month one clears A and adds $1 interest to B. Month two adds $1.01 to B. The freed $1,000 budget pays the remaining $102.01. Both avalanche and snowball finish in two months with $2.01 of total interest.

```sh
planfi invest calculate debt-payoff debt.json
```

## 4. Interest on month-end deposits

**Input.** Cash opens at $0 and receives $100 at each month end. Annual growth is 12% effective. Read the cash column in USD. The request also has a separate brokerage contribution.

**Arithmetic.** With monthly rate `r = 1.12^(1/12) − 1`, closing cash each month is `previous × (1 + r) + 100`. Month one closes at $100.00. After twelve deposits, `100 × ((1 + r)^12 − 1) / r` rounds to $1,264.65.

```sh
planfi --json ops forecast < cash.json
```

## 5. Historical windows shrink with the remaining horizon

**Input.** A retiree has $40,000, spends $100 monthly, and has twelve months to project. The local history contains twelve monthly returns of zero.

**Arithmetic.** Twelve monthly observations contain one contiguous twelve-month window. After eleven withdrawals the reserve is $38,900 and one month remains. There are twelve possible one-month windows. The embedded forecast and a standalone backtest at that date must both report twelve.

```sh
planfi invest forecast -market flat.json -monthly -months 11 history.json
planfi invest backtest -market flat.json direct.json
```

## 6. Financing a car in the month of retirement

**Input.** Start at age 64 with $5,000 in brokerage and $1,000 in cash. A $10,000 car closes at age 65, twelve months later. The $2,000 down payment comes from brokerage. The five-year loan has zero interest, and the car has zero depreciation. In month 13 retirement spending draws $100 from brokerage and the first principal installment draws $8,000 ÷ 60 from cash.

| Month end | Cash | Brokerage | Car | Loan | Net worth |
| --- | ---: | ---: | ---: | ---: | ---: |
| 12, at closing | $1,000.00 | $3,000.00 | $10,000.00 | $8,000.00 | $6,000.00 |
| 13, after spending and payment | $866.67 | $2,900.00 | $10,000.00 | $7,866.67 | $5,900.00 |

The installment reduces cash and principal equally. The $100 withdrawal explains the entire decrease in net worth. Values are rounded at display.

Run this case from any directory using only the installed binary. The request selects 13 months, so each forecast returns the opening row and 13 monthly rows.

```sh
planfi ops example retire-and-buy | planfi --json ops forecast
planfi ops example retire-and-buy | planfi --json invest forecast -
```

In the typed response, read `result[13].cash.amount` and `result[13].netWorth.amount` for the closing balances. Find the entry with `goalId` equal to `car` in each month’s `purchaseLoans`. Its USD balance goes from $8,000 at closing to $7,866.67 after the first payment. In a household with other loans, `debtBalance` includes those too. The detailed report also shows the brokerage and vehicle values.

To change annual spending and compare two versions of this household, run `planfi guide integration`. [Edit an assumption and compare the plans](integration.md#compare-two-retirement-plans-from-the-binary)
