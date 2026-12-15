---
"planfi-cli": minor
---

Add independent financial decision conformance cases (`examples/financial-cases/groups/compare-charitable-giving.json`) for `ops compare-charitable-giving` covering 2026 OBBBA equal-horizon QCD vs. DAF bunching vs. annual cash (Case A), IRC §170(p) non-itemizer cash cap vs. DAF exclusion (Case B), 37%-bracket IRC §68 2/37 cap + 0.5% AGI floor + appreciated-lot LTCG/NIIT avoidance (Case C), 30% AGI cap + IRC §170(d)(1)(C) floor rescue + Treas. Reg. §1.170A-10(a)(2) off-year standard-deduction carryforward control (Case D), and 2-year Medicare IRMAA cliff avoidance via QCD (Case E1). Document `compare-charitable-giving` with runnable examples in `docs/operations-forecasts.md`, document enacted 2026 OBBBA charitable and IRC §68 rules in `docs/invest-retirement-tax.md`, add a pointer from legacy `invest calculate charitable-giving` to `ops compare-charitable-giving` in `docs/invest-calculators.md`, and audit all `#690` files in `release-files.txt`.

Calculation impact: Zero historical replay delta on existing forecasts, saved receipts, or existing conformance groups under `rulesVersion: "2026.7"`. This slice adds conformance coverage, offline documentation, release-manifest registration, and release notes for the strictly additive `compare-charitable-giving` operation.
