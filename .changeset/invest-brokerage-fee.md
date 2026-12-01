---
"planfi-cli": minor
---

Set an effective annual brokerage fee with the optional `stocks.annualFee` in a plan or `planning.Stocks.AnnualFee` in Go.

Calculation impact: On $10,000 at a flat gross return, a 1% annual fee closes year one at $9,900 instead of $10,000. Omitted and zero fees preserve prior results. Supply a gross return when entering a fee separately.
