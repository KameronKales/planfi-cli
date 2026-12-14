# Check when card statements close

Use a development build that lists `upcoming-card-statements` in `./planfi ops catalog`. The example creates a temporary household and reads the saved card's cycle for the January 2031 payment.

```sh
db="$(mktemp -d)/budget.sqlite"
echo '{"id":"everyday","name":"Everyday Card","closing_day":26,"payment_day":20}' |
  ./planfi --db "$db" budget save-card -
./planfi ops sample upcoming-card-statements |
  ./planfi --db "$db" --json ops upcoming-card-statements
```

The statement closes on December 26, 2030 and the payment is due January 20, 2031. The response shows `statementEntered: false`. Use `budget save-card-statement` when you know the total, then see the payment in `ops budget-calendar`.
