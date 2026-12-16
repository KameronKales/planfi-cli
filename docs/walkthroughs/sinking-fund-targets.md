# Track non-monthly bill sinking-fund targets and cash-flow shocks

This walkthrough computes steady-state and catch-up monthly sinking-fund reserve targets for upcoming quarterly and annual bills using `ops sinking-fund-targets`, verifies shared-category reserve conservation and bill overrides, and catches imminent cash-flow shocks before due day.

```sh
set -eu
db="$(mktemp -d)/sinking-funds.sqlite"

# 1. Seed a synthetic household with $1,000.00 opening cash on 2026-04-01,
#    an annual $1,200.00 auto insurance bill due 2026-07-01, and $200.00
#    already reserved in the insurance envelope.
echo '{"date":"2026-04-01","amount":{"currency":"USD","amount":"1000.00"}}' |
  ./planfi --db "$db" --json ops set-opening-cash
echo '{"entry":{"id":"auto-insurance","name":"Auto Insurance","kind":"expense","category":"insurance","frequency":"annual","startDate":"2026-07-01","amount":{"currency":"USD","amount":"1200.00"}}}' |
  ./planfi --db "$db" --json ops save-entry
echo '{"id":"seed-ins","date":"2026-04-01","to":"insurance","amount":{"currency":"USD","amount":"200.00"}}' |
  ./planfi --db "$db" --json ops move-category-funds

# 2. Check sinking-fund targets on 2026-04-01.
#    Steady-state accrual is $100.00/mo, but with $1,000.00 remaining and
#    3 funding opportunities left, requiredThisMonth is $333.34 (catchUpDelta $233.34),
#    emitting a catch_up_spike warning alert.
echo '{"date":"2026-04-01","horizonMonths":12}' |
  ./planfi --db "$db" --json ops sinking-fund-targets

# 3. Add a quarterly $300.00 HOA bill due 2026-06-01 and override that occurrence
#    to $360.00, plus an imminent $500.00 property tax bill due 2026-04-20.
hoa_rev="$(echo '{"entry":{"id":"hoa-dues","name":"HOA Dues","kind":"expense","category":"hoa","frequency":"quarterly","startDate":"2026-06-01","amount":{"currency":"USD","amount":"300.00"}}}' |
  ./planfi --db "$db" --json ops save-entry | python3 -c 'import json,sys; print(json.load(sys.stdin)["result"]["revision"])')"
echo "{\"id\":\"hoa-dues\",\"month\":\"2026-06\",\"amount\":{\"currency\":\"USD\",\"amount\":\"360.00\"},\"revision\":\"$hoa_rev\"}" |
  ./planfi --db "$db" --json ops set-bill-override
echo '{"entry":{"id":"property-tax","name":"Property Tax","kind":"expense","category":"taxes","frequency":"annual","startDate":"2026-04-20","amount":{"currency":"USD","amount":"500.00"}}}' |
  ./planfi --db "$db" --json ops save-entry

# 4. Re-run sinking-fund-targets on 2026-04-05.
#    Property Tax has 1 opportunity left (imminent_shortfall: $500.00), HOA Dues
#    targets $360.00 while keeping steadyStateMonthly anchored at $100.00, and
#    totalRequiredThisMonth ($1,013.34) exceeds availableToAssign ($800.00),
#    emitting unassigned_shortfall ($213.34).
echo '{"date":"2026-04-05","horizonMonths":12}' |
  ./planfi --db "$db" --json ops sinking-fund-targets
```

`sinking-fund-targets` runs inside a single read-only household snapshot and writes nothing. Use `ops move-category-funds` or `ops apply-envelope-funding` to allocate unassigned cash into envelopes.
