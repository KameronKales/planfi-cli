---
"planfi-cli": minor
---

Breaking during preview: Budget records now represent opening cash with a known/unknown observation. Replace a Go nil check with `records.OpeningCash.Value()`. In JSON, check `openingCash.status` and read the record under `openingCash.value` when known. A known zero retains its amount, date and edit revision.

Go and JSON plans accept typed pension income, debts and owner-occupied properties with optional mortgages. The release includes six independently worked financial cases and a developer integration exercise.

Calculation impact: Existing plan calculations are unchanged. The new fields feed the existing projections. With the supplied advanced plan, opening net worth is $201,800.00 and month one closes at $201,500.25 through either Go or the CLI. The Budget change affects the representation of missing evidence, with no change to cash balances or stored data.
