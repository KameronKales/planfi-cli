# Edit a Budget schedule and save a dated quote

Use a development build whose catalog includes `delete-entry`, `reconcile-month`, `save-quotes` and `list-quotes`. This POSIX shell example uses jq, a local PlanFi binary and a fresh synthetic household.

```sh
book="$(mktemp -d)/household.sqlite"
ops() { ./planfi --db "$book" --json ops "$@"; }
echo '{"date":"2024-02-01","amount":{"currency":"USD","amount":"10.07"}}' | ops set-opening-cash
entry=$(echo '{"entry":{"id":"bus","name":"Bus ticket","kind":"expense","frequency":"once","startDate":"2024-02-02","amount":{"currency":"USD","amount":"2.50"}}}' | ops save-entry)
echo "$entry" | jq '{id:"bus",revision:.result.revision}' | ops delete-entry
echo '{"month":"2024-02","actual":{"currency":"USD","amount":"0.00"}}' | ops reconcile-month
echo '{"month":"2024-02"}' | ops budget-month
```

Removing the ticket restores the projected close to $10.07. The confirmed balance is a known $0.00 and the variance is −$10.07. For a correction, copy `result.reconciliation.revision` from the last read into the request's `revision`. Deleting an entry also requires its current revision, available from `budget-records`.

```sh
echo '{"items":[{"symbol":"DEMO","price":{"currency":"USD","amount":"42.125"},"asOf":"2024-02-29T20:00:00Z","source":"synthetic"}]}' | ops save-quotes
echo '{"symbols":["demo"]}' | ops list-quotes
```

The read returns DEMO at $42.125 per share, with the source and UTC market time. Omit the symbol filter to list all dated quotes. An older observation rejects the whole write. Saved forecasts use these prices offline.
