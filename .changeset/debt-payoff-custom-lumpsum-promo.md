---
"planfi-cli": minor
---

Add optional `customOrder`, `lumpSumPayments`, and per-loan `promo` (`postPromoApr`, `promoEndMonth`, `deferredInterest`) to `planfi --json ops compare-debt-payoff`, `planning.CompareDebtPayoff`, and `(*planning.Household).CompareDebtPayoff`.

Calculation impact: Existing requests that omit `customOrder`, `lumpSumPayments`, and `promo` produce identical wire responses (`custom` is omitted when `customOrder` is absent) and identical figures (e.g., AC1 remains `$3,434.68` baseline, `$1,056.26` avalanche, `$1,307.37` snowball). On a `$1,000.00` 0% promo card expiring at `2026-04` (`postPromoApr: 0.24`, `deferredInterest: true`, `$100.00` minimum, `asOf: 2026-01-31`), paying `$233.34` extra/month retires the balance at `2026-04` with `$0.00` interest, whereas `$233.33` extra/month leaves `$0.01` unpaid at `2026-04` and capitalizes `$40.00` of accrued deferred interest for `$40.80` total interest in 4 months (`$0.00` when `deferredInterest: false`). Adding a `$2,500.00` windfall in `2026-04` to AC1 keeps baseline at `$3,434.68` (56 months) while cutting avalanche to `$476.66` (12 months) and snowball to `$660.51` (12 months). Prioritizing a `$1,500.00` 0%->29.99% deferred-interest promo loan ahead of a `$1,000.00` 24% card via `customOrder` yields `$83.88` total interest versus `$175.31` under both avalanche and snowball.
