# Refresh a cached bank register

On the development CLI, an app can refresh posted transactions from an existing household with a single read. Replace the example database path and destination:

```sh
printf '%s\n' '{"destination":"checking"}' | planfi --db household.sqlite --json ops bank-register-changes -
```

The initial result contains one upsert for each active bank posting and a cursor. Key your local rows by destination and the original `posting.fitId`. The posting also carries its current correction ID, write revision, payee, date, signed USD amount and category allocations. Each `statementDates` entry identifies a completed bank statement that selected this posting or a correction, even when the posting has since changed.

For the next poll, save the previous result’s complete `cursor` object as the `cursor` member of a request alongside the same `destination`. Pass the request directly:

```sh
planfi --db household.sqlite --json ops bank-register-changes next-poll.json
```

Replace cached rows from `upserts`, remove the original FITIDs in `removed` and persist the new cursor together. Amounts and dates are current values as of one committed read. Multiple intervening edits to a row produce its latest state. A repeated poll with the current cursor returns empty lists. A confirmed bank deletion removes a previously cached original ID. A failed or retried import cannot create a second posting in the cache.

Use each cursor only with its original household and destination. After copying or replacing a database with a different history, request a fresh snapshot. The operation reads the local store and works with memory, SQLite or PostgreSQL through the Go library. Host applications choose how to authenticate users and transport results to other devices.

Each read checks the ordered Budget audit history in bounded batches. The response contains only changed rows after the saved cursor. Large histories can take longer to scan. Start a new cache when switching households or restoring a copy with different write revisions.
