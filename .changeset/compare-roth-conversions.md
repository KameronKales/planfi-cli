---
"planfi-cli": minor
---

Add the read-only `compare-roth-conversions` typed operation (`planning.CompareRothConversions` and `planfi --json ops compare-roth-conversions`) to compute exact cent-accurate 2026 Roth conversion headroom against the next federal ordinary bracket, ACA Marketplace 400% FPL subsidy cliff, and Medicare IRMAA two-year lookback surcharge tier, and replay deduplicated conversion candidates through the forecast engine without opening a household database.

Calculation impact: existing `ops forecast` calculations are unchanged (verified across the full test and conformance suites). The new `compare-roth-conversions` operation shares the annual ordinary taxable-income model with `householdIRAs` and solves non-linear headroom exactly to the cent: for a single 65-year-old with `$55,000` ordinary income, 12% bracket headroom is `$19,550.00` (tax rises from `$3,454.00` to `$5,800.00`); at `$80,000` inside the 6% senior deduction phaseout, exact 22% headroom is `$46,745.28` (`+$10,901.00` tax) instead of naive `$49,550.00`; for a CA Marketplace household at `$60,000`, ACA 400% FPL headroom is `$2,600.00` (`$8,420.64` credit vs `$0.00` at `$2,600.01`); and for a Medicare lookback household at `$100,000` under `freeze_2027`, tier-1 headroom is `$12,000.00` (`$0.00` vs `$1,189.20` 2028 surcharge at `$12,000.01`).
