---
name: planfi-model-audit
description: Verify a PlanFi financial result or formula change against independently derived cash flows, historical withdrawals, or cited rules. Use for numerical discrepancies and scenario regression reviews.
---

# Audit a PlanFi calculation

When the appropriate household decision, election or success measure is unclear, use the [financial specialist](../planfi-financial-specialist/SKILL.md) to scope it. Use the resulting ledger and neighboring case as audit inputs. Return the observed public result and first divergence to the review or spec.

Identify the decision, units, dates and precise output field. Record the binary version or commit and the active dataset or tax-rule edition. Work with invented inputs and an explicit temporary database. Use the CLI checkout’s `CONTRIBUTING.md` for the owning calculation and `docs/data-sources.md` for reference data.

Write the expected outcome before running the engine. A useful minimal case makes two plausible implementations give different answers. Examples include a bill paid before a paycheck in a month that ends positive, a one-cent shortfall on the final retirement withdrawal, or a transfer that should affect each side exactly once. Change one assumption and predict which balances must move and which must stay fixed.

- For Budget, post a dated ledger in integer cents. Check end-of-day cash after all same-day postings, the first and last days below a reserve, and the first recovered close. An unknown opening balance and an observed zero have different meanings. For saved households, include reconciliations or card settlements when they are part of the question.
- For Invest, distinguish opening row zero from each completed month. Record the order of growth, deposits, withdrawals and loan payments under the selected model. For historical spending, test complete chronological windows and the first unpaid withdrawal. A funded-window share describes the selected history.
- For statutory calculations, verify the year and jurisdiction against a primary source. Cite the rule and compute a boundary case. A checked-in example is useful for repeatability. A separately derived expectation establishes numerical correctness.

For a quick check with an existing binary, run the [independent probes](scripts/check_models.py) with Python 3 from this skill directory:

```sh
python3 scripts/check_models.py /path/to/planfi
```

The probes cover a payday shift, return order with and without withdrawals, including partial funding after a loss, and a two-window median. Choose a separate check for the actual change. The repository also includes worked cases under `examples/financial-cases`. Compare the first divergent date, expected amount, actual amount and inputs. Add the smallest reproducer at the public entry point when fixing the engine. Report API parity separately from independent evidence.

## Add a financial decision to the shipping checks

Add new enduring public-CLI regression families as standalone files under `examples/financial-cases/groups/<family-id>.json` (auto-loaded alongside the base `examples/financial-cases/planning-conformance.json` by `check_conformance.py`, avoiding merge conflicts across parallel PRs; remember to list new group files in `release-files.txt`). Label each family as statute, household policy or model assumption. Supply its effective period and jurisdiction or mandate, authority and locator, rule edition, input assumptions, units, rounding and an independent derivation. Construct adjacent cases before trying the candidate: the day before/at/after a legal cutoff, two account types, or weights inside/on/outside a written band. Prefer synthetic households. Inspect the original agency rule and cited table for legal cases. Use the client's stated constraints for policy cases. Review the coverage and the expected result separately from the implementation.

Run `python3 examples/financial-cases/check_conformance.py PATH_TO_PLANFI` and the negative control in `scripts/test-conformance-gate.py`. A missing financial input needs an observable unknown result or an appropriate rejection. Identify unsupported elections explicitly with their expected financial treatment and reason. Never reclassify a supported failure as unsupported to turn CI green. For supported federal income tax comparisons, match year, filing unit, income definition, deductions, output line and rounding against the pinned independent Tax-Calculator job.

Workflow references: [PolicyEngine policy encoding](https://github.com/PolicyEngine/policyengine-skills/tree/196c7fe805a9f94eab615c35c71478c7bd0a70b4/skills/encode-policy-v2), [PolicyEngine review](https://github.com/PolicyEngine/policyengine-skills/tree/196c7fe805a9f94eab615c35c71478c7bd0a70b4/skills/review-program), and [portfolio rebalance review](https://github.com/anthropics/claude-for-financial-advisors/tree/15b480ab990c5dca7d026cfde017c7e95f61b974/skills/portfolio-rebalance-review). These inform the workflow. Each case records its own controlling source.
