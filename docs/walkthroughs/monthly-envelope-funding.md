# Fund monthly category envelopes in one step

This walkthrough sets saved monthly USD category spending targets, previews allocations from unassigned cash with `ops preview-envelope-funding`, applies them atomically with `ops apply-envelope-funding`, and shows how a second mid-month paycheck tops up remaining categories without double-funding already-satisfied envelopes.

```sh
set -eu
db="$(mktemp -d)/envelope-funding.sqlite"

# 1. Seed a synthetic household with $550.00 opening cash on 2026-04-01
#    and three saved April USD spending targets ($400.00, $200.00, $100.00).
echo '{"date":"2026-04-01","amount":{"currency":"USD","amount":"550.00"}}' |
  ./planfi --db "$db" --json ops set-opening-cash
echo '{"month":"2026-04","category":"groceries","target":{"currency":"USD","amount":"400.00"}}' |
  ./planfi --db "$db" --json ops save-category-spending-target
echo '{"month":"2026-04","category":"utilities","target":{"currency":"USD","amount":"200.00"}}' |
  ./planfi --db "$db" --json ops save-category-spending-target
echo '{"month":"2026-04","category":"dining","target":{"currency":"USD","amount":"100.00"}}' |
  ./planfi --db "$db" --json ops save-category-spending-target

# 2. Preview funding in priority order (read-only).
#    Proposes $400.00 for groceries ("funded"), $150.00 for utilities ("partial", $50.00 shortfall),
#    and $0.00 for dining ("unfunded", $100.00 shortfall), leaving $0.00 availableAfter.
echo '{"date":"2026-04-01","priorities":["groceries","utilities","dining"]}' |
  ./planfi --db "$db" --json ops preview-envelope-funding

# 3. Apply the previewed funding atomically.
echo '{"date":"2026-04-01","priorities":["groceries","utilities","dining"]}' |
  ./planfi --db "$db" --json ops apply-envelope-funding

# 4. Spend $120.00 on groceries on 2026-04-05 and receive a $500.00 paycheck on 2026-04-15.
echo '{"id":"groc-apr5","destination":"checking","date":"2026-04-05","payee":"Corner Market","amount":{"currency":"USD","amount":"-120.00"},"category":"groceries"}' |
  ./planfi --db "$db" --json ops save-manual-posting
echo '{"id":"pay-apr15","destination":"checking","date":"2026-04-15","payee":"Employer Payroll","amount":{"currency":"USD","amount":"500.00"}}' |
  ./planfi --db "$db" --json ops save-manual-posting

# 5. Re-run funding on 2026-04-15.
#    Groceries already received $400.00 for April (balance $280.00 + $120.00 month outflow),
#    so it reports "already_funded" with $0.00 required. Utilities receives $50.00 and dining
#    receives $100.00 (totalApplied: $150.00), leaving $350.00 availableToAssign.
echo '{"date":"2026-04-15","priorities":["groceries","utilities","dining"]}' |
  ./planfi --db "$db" --json ops apply-envelope-funding

# 6. Re-running again immediately after full funding is a no-op (moves: [], totalApplied: $0.00).
echo '{"date":"2026-04-15","priorities":["groceries","utilities","dining"]}' |
  ./planfi --db "$db" --json ops apply-envelope-funding
```

Pass the `targetRevisions` map returned by `preview-envelope-funding` as `expectedRevisions` on `apply-envelope-funding` to guard against concurrent target edits (`revision_conflict` at `/expectedRevisions/<category>`). Set `"shortfallPolicy": "fail"` to fail closed (`invalid_input` at `/shortfallPolicy`, writing zero moves) whenever assignable cash cannot cover all saved targets.
