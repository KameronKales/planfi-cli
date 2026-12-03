# TypeScript contracts for the installed CLI

The development CLI can generate a declaration file for any operation listed by `planfi ops catalog`. Generate types using the same build your application invokes. These read-only commands work before a household is created.

```sh
planfi ops typescript set-opening-cash > set-opening-cash.d.ts
planfi ops typescript budget-records > budget-records.d.ts
planfi ops schema set-opening-cash
```

Each file exports `Request`, `Result` and `Response`. The last type describes the full `--json` response, including errors. A USD amount has a literal currency of `"USD"` and a decimal string. A known balance has a value even when it is zero. An unknown balance has only its status. The CLI validates dates, decimal precision, ranges and record revisions at runtime.

To inspect an existing household, use its database path and send an empty object to the read operation:

```sh
printf '%s\n' '{}' | planfi --db household.sqlite --json ops budget-records -
```

For a POSIX shell demonstration, start a separate temporary household:

```sh
demo=$(mktemp -d)
printf '%s\n' '{"date":"2026-01-01","amount":{"currency":"USD","amount":"100.01"}}' | planfi --db "$demo/household.sqlite" --json ops set-opening-cash -
printf '%s\n' '{}' | planfi --db "$demo/household.sqlite" --json ops budget-records -
```

The opening observation has status `known` and `openingCash.value.amount.amount` equals `"100.01"`. Reusing the returned revision allows the next write to change the amount to `"100.02"`.
