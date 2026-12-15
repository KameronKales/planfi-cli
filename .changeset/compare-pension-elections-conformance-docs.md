---
"planfi-cli": minor
---

Add independent financial decision conformance cases (`examples/financial-cases/groups/compare-pension-elections.json`) for `ops compare-pension-elections` covering Cases A (3 longevity cells + invariant IRS Table 4 EPV), B (IRC §6013(a)(3) year-of-death MFJ preservation + 2027-death adjacent widow's-tax/OBBBA control), C1/C2 (IRC §72(t) pre-59½ Traditional IRA penalty asymmetry vs. Rule-of-55 direct taxable cash-out), D (COLA + non-round cents `$1,875.07/mo` / `$250,000.03` + Table II -> spousal treat-as-own gap -> Table III RMD resumption), E (Table 4 single-life EPV cent parity), and F1 (fail-closed `specialCircumstances`). Update offline guides in `docs/operations-forecasts.md`, `docs/invest-calculators.md` (legacy `guaranteed-income` pointer), and `docs/invest-retirement-tax.md`, and audit all `#691` files in `release-files.txt`.

Calculation impact: additive read-only operation; zero replay delta on existing forecasts.
