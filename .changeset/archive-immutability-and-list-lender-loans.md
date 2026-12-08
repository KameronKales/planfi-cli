---
"planfi-cli": minor
---

Enforce archive immutability across lender loans and investment accounts, preserve `loan.archived: true` in `LoanRegister`, and add the `list-lender-loans` operation (`includeArchived` filter, ascending `id` sort, `[]` when empty).

Calculation impact: Existing historical loan registers and investment valuations are unchanged; `LoanRegister` now preserves `loan.archived: true` on archived loans, and attempts to mutate or post new activity to archived loans or investment accounts now fail closed with `invalid_input` and zero mutation.
