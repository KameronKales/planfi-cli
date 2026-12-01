---
name: planfi-model-audit
description: Verify a PlanFi financial result or formula change against independently derived cash flows, historical withdrawals, or cited rules. Use for numerical discrepancies and scenario regression reviews.
---

# Audit a PlanFi calculation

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
