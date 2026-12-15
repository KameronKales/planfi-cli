# Categorize repeat merchants on import

Save a household rule once to put new purchases from an imported payee into a category. The example uses two purchases from Rowan Market with different point-of-sale suffixes. Start in the repository root with a development build and a fresh database.

```sh
book=$(mktemp -d)/household.sqlite
./planfi --db "$book" ops save-merchant-rule examples/merchant-rule.json
printf '%s' '{"date":"2024-01-01","amount":{"currency":"USD","amount":"500.00"}}' | ./planfi --db "$book" ops set-opening-cash
./planfi --db "$book" ops import-bank-statement examples/merchant-first.json
./planfi --db "$book" ops preview-bank-statement examples/merchant-next.json
./planfi --db "$book" ops import-bank-statement examples/merchant-next.json
./planfi --db "$book" ops import-bank-statement examples/merchant-next.json
printf '%s' '{"month":"2024-01"}' | ./planfi --db "$book" ops category-spending
printf '%s' '{"month":"2024-01"}' | ./planfi --db "$book" ops budget-month
```

The first import explicitly allocates $32. The second preview identifies the saved rule ID and revision and proposes $48 in groceries. Replay reports a duplicate. January has two purchases totaling $80 and $420 closing cash.

Use `ops merchant-rules` with `{}` to list the household's rules. Send a returned rule, including its revision, to `ops save-merchant-rule` to change it. Set `disabled` to true to pause it. A stale edit returns a revision conflict. For a preview-and-confirm UI, include the preview's `ruleSetRevision` in the import request. A concurrent rule edit then requires a fresh preview. Without this field the import uses the rules current at commit.

`payeeContains` is a literal substring of the bank's payee name. Matching ignores case and collapses whitespace. A supplied `destination` matches that account name exactly. Omitting it applies the rule across household accounts. Saving a rule leaves previous purchases alone. The original payee, signed amount, date, and FITID remain the bank's evidence.

Rules apply to new purchases after transfer and schedule matching. Credits, refunds, matched schedules, transfers, and corrections keep their existing classifications. An explicit allocation or split overrides all rules. If multiple rules match one debit, preview lists their IDs and import requires an explicit allocation or rule edit. Use `attribute-bank-posting` to revise an existing purchase. Subsequent unannotated imports preserve that choice.

## Preview and apply rules retroactively

To categorize already-imported purchases after adding or refining a rule, run `preview-merchant-rules` (read-only) and then `apply-merchant-rules` (atomic bulk write) against the household.

```sh
retro=$(mktemp -d)/household.sqlite
printf '%s' '{"date":"2024-01-01","amount":{"currency":"USD","amount":"500.00"}}' | ./planfi --db "$retro" ops set-opening-cash
./planfi --db "$retro" ops import-bank-statement examples/merchant-next.json
./planfi --db "$retro" ops save-merchant-rule examples/merchant-rule.json
printf '%s' '{"destination":"checking","fromDate":"2024-01-01","throughDate":"2024-01-31"}' | ./planfi --db "$retro" --json ops preview-merchant-rules
printf '%s' '{"destination":"checking","fromDate":"2024-01-01","throughDate":"2024-01-31"}' | ./planfi --db "$retro" --json ops apply-merchant-rules
printf '%s' '{"month":"2024-01"}' | ./planfi --db "$retro" --json ops category-spending
```

By default (`scope: "uncategorized"`), retroactive evaluation inspects only uncategorized eligible purchase debits and leaves credits, refunds, transfers, loan splits, matched schedules, voided postings, and manually attributed purchases untouched. Use `scope: "rule_attributed"` to re-run updated rules over uncategorized and previously rule-attributed purchases while still protecting manual attributions, or `scope: "all"` to opt in to overwriting manual attributions. Pin `ruleSetRevision` and `snapshotRevision` from `preview-merchant-rules` in `apply-merchant-rules` to require a fresh preview on concurrent rule or posting edits. If any in-scope posting matches multiple rules, preview reports `ready: false` with `status: "conflict"` and `apply-merchant-rules` fails atomically with zero writes.

Go callers use `Household.SaveMerchantRule`, `Household.MerchantRules`, `Household.PreviewBankStatement`, `Household.ImportBankStatement`, `Household.PreviewMerchantRules`, and `Household.ApplyMerchantRules` with the same fields.
