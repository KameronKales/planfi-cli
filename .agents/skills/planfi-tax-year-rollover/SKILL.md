---
name: planfi-tax-year-rollover
description: Roll over PlanFi's versioned U.S. federal tax rules, RMD tables and statutory contribution or insurance limits to a new tax year while preserving historical replay. Use when adding a new tax year, updating IRS brackets or retirement/HSA/529/FDIC limits, or auditing statutory coverage.
---

# Roll over PlanFi statutory rules to a new tax year

Follow the tax-release procedure in `docs/data-sources.md` and pair with [financial specialist](../planfi-financial-specialist/SKILL.md) and [model audit](../planfi-model-audit/SKILL.md). Keep registry figure additions separate from calculator year-support changes unless both are explicitly verified.

## Rollover procedure

1. **Gather primary authorities.** Cite the exact IRS Revenue Procedure, Publication, Treasury Regulation or FDIC rule, effective tax year, filing statuses and jurisdiction for every updated figure (federal income brackets, standard deductions, capital gains thresholds, RMD divisors, IRA/401(k)/HSA/529 limits, Social Security wage base or earnings test, FDIC limits).
2. **Update the versioned registry, not historical years.** Never overwrite prior tax-year tables in place; append the new tax year and bump the tax-rule edition metadata so `planfi data tax` reports all supported years accurately.
3. **Derive independent boundary cases before running the engine.** For each changed threshold or cap, compute an exact cent-level expectation on both sides of the boundary (e.g., $1 below and $1 above a bracket or contribution cap).
4. **Verify against reference and conformance suites:**
   - Run `go test ./...` and `go vet ./...`.
   - Run `python3 scripts/check-taxcalc-reference.py` when federal tax units overlap.
   - Run `python3 examples/financial-cases/check_conformance.py ./planfi --report /tmp/planfi-conformance.json` and `python3 scripts/test-conformance-gate.py ./planfi`.
   - Run `python3 examples/benchmarks/verify.py ./planfi`.
5. **Verify backward replay continuity.** Replay frozen forecast receipts and saved reviews captured under prior tax-year editions and confirm their numbers remain identical (or surface `incompatible_version` only where documented).
6. **Document and release.** Update `docs/data-sources.md` and add a Changeset detailing the new tax year, primary source citations and concrete numerical calculation impact per `docs/releases.md#calculation-compatibility`.
