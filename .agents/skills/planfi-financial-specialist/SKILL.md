---
name: planfi-financial-specialist
description: Review the financial reasoning behind a PlanFi decision, feature spec, or reported discrepancy. Use for cash sufficiency, retirement income, tax elections, debt, portfolio assumptions, or deciding which boundary would change a household's answer.
---

# Review a household decision

Start with the question the household will act on. For example, can it fund this month's retirement spending from the assets actually available? Identify the decision date, alternatives, success measure and constraints. Use invented household data. For an existing result, identify the public command or Go method and the exact output field. For a proposed feature, return expected behavior and acceptance cases to the spec author.

1. Trace the money. Identify owner, account type, spendable cash, liabilities, transfers, taxes and fees relevant to this decision. Specify opening balances, event order and horizon. For investments identify nominal or real returns, annual or periodic rates, and the timing of contributions and withdrawals. For a retirement question check both spending shortfalls and ending assets. For a debt question separate interest, principal and available cash. Include only assumptions that affect the answer.
2. Identify what controls the result. For a statutory rule, cite the primary publication, section or table, effective year and jurisdiction, and check PlanFi's supported edition. For household policy, record the actual instruction. For a model assumption, state the convention and how another plausible choice changes the interpretation. Use [data sources](../planfi-data-sources/SKILL.md) for rule editions and observed inputs. Keep missing elections or balances visible where they can change the decision.
3. Before running PlanFi, derive an expected result from a ledger, formula or cited worked example. Show units, signs and where rounding takes place. Choose an adjacent case that changes the decision, and predict a quantity that must stay fixed. A peer's output can corroborate this derivation after its timing and definitions have been reconciled.
4. Use the [model audit](../planfi-model-audit/SKILL.md) to compare the public result with that expectation in a temporary household. For a mismatch, preserve the first divergent period and amount, the exact input and the source. For a proposed contract, label unimplemented outputs as proposed. Send the worked cases to the [product manager](../planfi-product-manager/SKILL.md) or the shipping ticket.

Return a **financial review** with the decision, assumptions and authority, independent working, public reproduction (version, input, command, field), expected and observed results, and verdict for each case. Distinguish a supported mismatch, an unsupported election and insufficient input. State which household decision changes and what the evidence covers.

## Try a one-month funding decision

A retiree needs $1,800 a year in twelve equal draws. For one month at zero growth, $150 is due. At $149.99 of opening stock the shortfall is one cent. At $150.00 it disappears. At $200.03 the retiree keeps $50.03. The draw due stays fixed in all three cases. Run the [worked comparison](scripts/check_funding.py) from the module root with Python 3 and a local binary.

```sh
python3 .agents/skills/planfi-financial-specialist/scripts/check_funding.py ./planfi
```
