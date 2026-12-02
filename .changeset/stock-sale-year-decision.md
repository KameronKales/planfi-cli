---
"planfi-cli": patch
---

Tax the stock sale in its payment year.

Calculation impact: The plan basis adds ordinary income in the distribution year. Plan appreciation realized on sale receives long-term treatment; additional gains use the post-distribution holding period. A zero holding period means the same tax year. For a fractional year, set saleInDistributionYear explicitly if the sale occurs that year. Enter saleYearOrdinaryTaxableIncome before the modeled basis and gains to override the income assumption. With $60,000 taxable basis, a $70,000 immediate sale and $0 other taxable income, the $10,000 gain adds $1,500 of federal tax for a single filer.
