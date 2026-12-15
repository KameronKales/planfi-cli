---
"planfi-cli": minor
---

Expose native Budget card schedules and statement booking as typed PlanFi operations (`ops save-card` / `Household.SaveCard` and `ops save-card-statement` / `Household.SaveCardStatement`) with Draft 2020-12 schemas, embedded examples, typed USD amounts, optimistic revision checks, and MCP `--allow-writes` gating while keeping legacy `budget save-card` and `budget save-card-statement` commands compatible.

Calculation impact: Purely additive typed API and CLI/MCP surface reusing Budget's existing card identity, payment-month cycle resolution, estimate replacement, explicit-zero handling, revision checks, and booked-date preservation. Existing cash-flow, reserve, and forecast calculations are unchanged.
