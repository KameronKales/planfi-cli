---
"planfi-cli": minor
---

Project employee and employer contributions, voluntary retirement withdrawals and required minimum distributions from the same owner-held traditional accounts. Run `planfi ops example retirement-account-lifecycle | planfi --json ops forecast` for a two-owner example. Go and CLI callers can read each owner's RMD in nominal and first-projection-year USD.

Calculation impact: Two owners starting with $30,000 each and zero return would have a $1,219.51 first RMD for the older owner under the opening-balance-only assumption. Opting into $6,600 of first-year contributions per owner and two years of $12,000 annual household withdrawals brings each prior December balance to $24,600. The older owner’s first RMD becomes $1,000 and counts toward that year’s gross withdrawal target. Existing plans opt in by adding owner contribution schedules or a household withdrawal target.
