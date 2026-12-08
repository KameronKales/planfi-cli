---
"planfi-cli": minor
---

Add built-in USD bank and credit-card CSV institution presets (`chase-checking`, `chase-card`, `amex-card`, `capital-one-card`) and fail-closed `"auto"` header detection to `preview-bank-statement` and `import-bank-statement`, along with opt-in `csvMapping.amountFormat: "currency"`, `csvMapping.invertAmountSign`, `csvRunningBalanceOpening`, Go discovery helpers (`planning.BankCSVPresets`, `planning.DetectBankCSVPreset`), CSV DoS caps (64 columns, 100,000 rows), and fuzz coverage.

Schema note: adds optional request fields (`csvPreset`, `csvRunningBalanceOpening`, `csvMapping.amountFormat`, `csvMapping.invertAmountSign`) and an intentional additive v0 result field `BankStatementResult.csvPreset` (`omitempty`, emitted only when `req.CSVPreset != ""`) so `"auto"` callers can audit the resolved preset before committing. Existing OFX and manual `csvMapping` runtime JSON outputs and `rowToken` digests are unchanged.

Calculation impact: Existing manual `csvMapping` (`amountFormat` omitted/`"plain"`, `invertAmountSign: false`) and OFX statement calculations are unchanged. Under the new `amex-card` preset (or opt-in `invertAmountSign: true`), positive Amex charges normalize to negative PlanFi USD cents and negative/parenthesized credits normalize to positive USD cents with exact integer-cent parsing: on a $1,000.05 opening checking balance with $250.00 assigned to groceries, a $120.07 Amex purchase, $20.03 refund, and ($80.00) paired autopay payment from Chase Checking (verified against running balance $920.05) yield $100.04 net groceries spending, $20.04 card liability (`cardPaymentReserve`), $149.96 groceries envelope, $750.05 unassigned cash, $920.05 checking close, and $900.01 net assets.
