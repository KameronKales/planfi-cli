# Estimate retirement spending from reconciled groceries

## Use an existing household

Choose the database, complete months, account and category to review. This operation reads the selected household.

```sh
./planfi --db "household.sqlite" ops retirement-spending-baseline <<'JSON'
{
  "firstMonth": "2026-01",
  "lastMonth": "2026-02",
  "destinations": ["checking"],
  "categories": ["groceries"]
}
JSON
```

## Set up the example in a temporary household

The following commands import the synthetic statement and close January and February. The $50 refund belongs to groceries. The $1,000 roof repair belongs to a separate category.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "110",
  "accountId": "0001",
  "destination": "checking",
  "csvMapping": {
    "currency": "USD",
    "dateFormat": "YYYY-MM-DD",
    "dateColumn": "Date",
    "payeeColumn": "Merchant",
    "referenceColumn": "Reference",
    "amountColumn": "Amount"
  },
  "statement": "Date,Merchant,Amount,Reference\n2026-01-15,Grocer,-600.00,A\n2026-02-02,Grocer,-500.00,B\n2026-02-24,Grocer refund,50.00,C\n2026-02-26,Roof repair,-1000.00,D\n",
  "allocations": {
    "A": [{"category": "groceries", "amount": {"currency": "USD", "amount": "600.00"}}],
    "B": [{"category": "groceries", "amount": {"currency": "USD", "amount": "500.00"}}],
    "C": [{"category": "groceries", "amount": {"currency": "USD", "amount": "50.00"}}],
    "D": [{"category": "one-time", "amount": {"currency": "USD", "amount": "1000.00"}}]
  }
}
JSON

./planfi --db "$work/household.sqlite" ops finish-bank-reconciliation <<'JSON'
{
  "destination": "checking",
  "date": "2026-01-31",
  "bankClose": {"currency": "USD", "amount": "2400.00"},
  "opening": {"date": "2026-01-01", "amount": {"currency": "USD", "amount": "3000.00"}}
}
JSON

./planfi --db "$work/household.sqlite" ops finish-bank-reconciliation <<'JSON'
{"destination": "checking", "date": "2026-02-28", "bankClose": {"currency": "USD", "amount": "950.00"}}
JSON
```

## Compare the observed spending

The grocery request returns `observedNet.amount` of $1,050 and `desiredAnnualSpend.amount` of $6,300. Including the roof repair raises the annual estimate to $12,300.

```sh
./planfi --db "$work/household.sqlite" ops retirement-spending-baseline <<'JSON'
{
  "firstMonth": "2026-01",
  "lastMonth": "2026-02",
  "destinations": ["checking"],
  "categories": ["groceries"]
}
JSON

./planfi --db "$work/household.sqlite" ops retirement-spending-baseline <<'JSON'
{
  "firstMonth": "2026-01",
  "lastMonth": "2026-02",
  "destinations": ["checking"],
  "categories": ["groceries", "one-time"]
}
JSON
```

## Extend the window through March

The first request returns `incomplete`. After reconciling the empty March statement at $950, the same request returns $4,200 annually.

```sh
./planfi --db "$work/household.sqlite" ops retirement-spending-baseline <<'JSON'
{
  "firstMonth": "2026-01",
  "lastMonth": "2026-03",
  "destinations": ["checking"],
  "categories": ["groceries"]
}
JSON

./planfi --db "$work/household.sqlite" ops finish-bank-reconciliation <<'JSON'
{"destination": "checking", "date": "2026-03-31", "bankClose": {"currency": "USD", "amount": "950.00"}}
JSON

./planfi --db "$work/household.sqlite" ops retirement-spending-baseline <<'JSON'
{
  "firstMonth": "2026-01",
  "lastMonth": "2026-03",
  "destinations": ["checking"],
  "categories": ["groceries"]
}
JSON
```

## Use a reviewed amount in a separate forecast

Check any linked expenses for overlap. Copy the complete January–February estimate into the separate plan’s `desiredAnnualSpend`. With $10,000 opening cash, the first month funds $525 and closes at $9,475. Change the amount to $4,200 to try the three-month estimate, which funds $350 and closes at $9,650.

```sh
./planfi --db "$work/household.sqlite" ops forecast <<'JSON'
{
  "plan": {
    "age": 65,
    "retirementAge": 65,
    "years": 1,
    "lifeExpectancy": 90,
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0,
    "desiredAnnualSpend": {"currency": "USD", "amount": "6300.00"},
    "cash": {
      "initialValue": {"currency": "USD", "amount": "10000.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    }
  },
  "months": 1
}
JSON
```
