# Check when card statements close

Use a development build that lists `save-card`, `save-card-statement`, and `upcoming-card-statements` in `./planfi ops catalog`. The example creates a temporary household, saves a card schedule, checks the upcoming statement cycle for the January 2031 payment, and books the statement total.

```sh
db="$(mktemp -d)/budget.sqlite"
./planfi ops sample save-card |
  ./planfi --db "$db" --json ops save-card
./planfi ops sample upcoming-card-statements |
  ./planfi --db "$db" --json ops upcoming-card-statements
./planfi ops sample save-card-statement |
  ./planfi --db "$db" --json ops save-card-statement
./planfi ops sample upcoming-card-statements |
  ./planfi --db "$db" --json ops upcoming-card-statements
```

The statement closes on December 26, 2030 and the payment is due January 20, 2031. The first lookup shows `statementEntered: false`. After booking `$10.07` with `ops save-card-statement` (or an explicit `$0.00` when the statement total is zero), `statementEntered` becomes `true`, the statement replaces that payment month's estimate once on January 20, and December 26 statement close creates no cash debit. Use `ops budget-calendar` to see how the payment affects cash and reserves.
