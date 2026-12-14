# Check whether a brokerage sweep quote is provisional

Use a development build that lists `readiness` under `./planfi --json ops schema investable-surplus`. The example starts a synthetic household with $60,000.00. It protects $50,000.00 and pays a $4,000.00 bill on January 9.

```sh
db="$(mktemp -d)/budget.sqlite"
echo '{"date":"2030-01-01","amount":{"currency":"USD","amount":"60000.00"}}' |
  ./planfi --db "$db" ops set-opening-cash
echo '{"entry":{"id":"rent","name":"Rent","kind":"expense","frequency":"once","startDate":"2030-01-09","amount":{"currency":"USD","amount":"4000.00"}}}' |
  ./planfi --db "$db" ops save-entry
echo '{"account":{"id":"broker","name":"Example Brokerage","owners":["alex"],"institution":"Example Custodian","kind":"brokerage","asOf":"2030-01-01","balance":{"status":"known","value":{"currency":"USD","amount":"0.00"}}}}' |
  ./planfi --db "$db" ops save-investment-account
echo '{"id":"everyday","name":"Everyday Card","closing_day":26,"payment_day":20}' |
  ./planfi --db "$db" budget save-card -
quote='{"date":"2030-01-01","throughDate":"2030-01-31","accountId":"broker","reserveFloor":{"currency":"USD","amount":"50000.00"},"shareBps":10000}'
echo "$quote" | ./planfi --db "$db" --json ops investable-surplus
echo '{"card_id":"everyday","payment_month":"2030-01","amount_cents":250000}' |
  ./planfi --db "$db" budget save-card-statement -
echo "$quote" | ./planfi --db "$db" --json ops investable-surplus
```

The first quote is provisional at $6,000.00. It flags the missing January 20 card payment. Entering the $2,500.00 statement moves the limiting date to January 20 and yields a ready estimate of $3,500.00. Both quotes are read-only. Review the paying account before making a transfer.
