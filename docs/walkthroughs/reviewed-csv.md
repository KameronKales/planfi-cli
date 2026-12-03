# Review bank rows before importing a CSV

Household ID MARKET-B, issuer decision match: two purchases $980.00, with refund $984.00; reconciled $984.00 (3 entries).
Household ID MARKET-B, issuer decision new: two purchases $980.00, with refund $984.00; reconciled $974.00 (4 entries).
Household ID ISSUER-100, issuer decision match: two purchases $980.00, with refund $984.00; reconciled $984.00 (3 entries).
Household ID ISSUER-100, issuer decision new: two purchases $980.00, with refund $984.00; reconciled $974.00 (4 entries).

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory. When one request needs a value returned by an earlier command, the `jq -c` lines copy that JSON field. You can also copy the indicated field from the saved response into the next request by hand. Commands marked as expected rejections exercise an invalid or stale request.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops set-opening-cash <<'JSON'
{"date": "2026-01-01", "amount": {"currency": "USD", "amount": "1000.00"}}
JSON

./planfi --db "$work/household.sqlite" ops preview-bank-statement > "$work/preview-bank-statement.json" <<'JSON'
{
  "destination": "checking",
  "accountId": "0001",
  "bankId": "110",
  "csvMapping": {
    "referencePolicy": "review_missing",
    "currency": "USD",
    "dateFormat": "YYYY-MM-DD",
    "dateColumn": "Date",
    "payeeColumn": "Payee",
    "amountColumn": "Amount"
  },
  "statement": "Date,Payee,Amount\n2026-01-05,Market,-10.00\n2026-01-06,Refund,4.00\n"
}
JSON
early_row1_token=$(jq -c '.rows[0].referenceReview.rowToken' "$work/preview-bank-statement.json")
early_row1_version=$(jq -c '.rows[0].referenceReview.candidateVersion' "$work/preview-bank-statement.json")
early_row2_token=$(jq -c '.rows[1].referenceReview.rowToken' "$work/preview-bank-statement.json")
early_row2_version=$(jq -c '.rows[1].referenceReview.candidateVersion' "$work/preview-bank-statement.json")

./planfi --db "$work/household.sqlite" ops preview-bank-statement > "$work/preview-bank-statement-2.json" <<'JSON'
{
  "destination": "checking",
  "accountId": "0001",
  "bankId": "110",
  "csvMapping": {
    "referencePolicy": "review_missing",
    "currency": "USD",
    "dateFormat": "YYYY-MM-DD",
    "dateColumn": "Date",
    "payeeColumn": "Payee",
    "amountColumn": "Amount"
  },
  "statement": "Date,Payee,Amount\n2026-01-05,Market,-10.00\n2026-01-05,Market,-10.00\n"
}
JSON
original_row1_token=$(jq -c '.rows[0].referenceReview.rowToken' "$work/preview-bank-statement-2.json")
original_row1_version=$(jq -c '.rows[0].referenceReview.candidateVersion' "$work/preview-bank-statement-2.json")
original_row2_token=$(jq -c '.rows[1].referenceReview.rowToken' "$work/preview-bank-statement-2.json")
original_row2_version=$(jq -c '.rows[1].referenceReview.candidateVersion' "$work/preview-bank-statement-2.json")

./planfi --db "$work/household.sqlite" ops budget-month <<'JSON'
{"month": "2026-01"}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<JSON
{
  "destination": "checking",
  "accountId": "0001",
  "bankId": "110",
  "csvMapping": {
    "referencePolicy": "review_missing",
    "currency": "USD",
    "dateFormat": "YYYY-MM-DD",
    "dateColumn": "Date",
    "payeeColumn": "Payee",
    "amountColumn": "Amount"
  },
  "statement": "Date,Payee,Amount\n2026-01-05,Market,-10.00\n2026-01-05,Market,-10.00\n",
  "csvReferences": {
    ${original_row1_token}: {
      "action": "new",
      "fitId": "MARKET-A",
      "candidateVersion": ${original_row1_version}
    },
    ${original_row2_token}: {
      "action": "new",
      "fitId": "MARKET-B",
      "candidateVersion": ${original_row2_version}
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops budget-month <<'JSON'
{"month": "2026-01"}
JSON

# PlanFi should reject this request.
if ./planfi --db "$work/household.sqlite" ops import-bank-statement <<JSON
{
  "destination": "checking",
  "accountId": "0001",
  "bankId": "110",
  "csvMapping": {
    "referencePolicy": "review_missing",
    "currency": "USD",
    "dateFormat": "YYYY-MM-DD",
    "dateColumn": "Date",
    "payeeColumn": "Payee",
    "amountColumn": "Amount"
  },
  "statement": "Date,Payee,Amount\n2026-01-05,Market,-10.00\n2026-01-06,Refund,4.00\n",
  "csvReferences": {
    ${early_row1_token}: {
      "action": "new",
      "fitId": "MARKET-C",
      "candidateVersion": ${early_row1_version}
    },
    ${early_row2_token}: {
      "action": "new",
      "fitId": "REFUND",
      "candidateVersion": ${early_row2_version}
    }
  }
}
JSON
then
  echo "Expected PlanFi to reject the request" >&2
  exit 1
fi

./planfi --db "$work/household.sqlite" ops budget-month <<'JSON'
{"month": "2026-01"}
JSON

./planfi --db "$work/household.sqlite" ops preview-bank-statement > "$work/preview-bank-statement-3.json" <<'JSON'
{
  "destination": "checking",
  "accountId": "0001",
  "bankId": "110",
  "csvMapping": {
    "referencePolicy": "review_missing",
    "currency": "USD",
    "dateFormat": "YYYY-MM-DD",
    "dateColumn": "Date",
    "payeeColumn": "Payee",
    "amountColumn": "Amount"
  },
  "statement": "Date,Payee,Amount\n2026-01-05,Market,-10.00\n2026-01-06,Refund,4.00\n"
}
JSON
refreshed_row1_version=$(jq -c '.rows[0].referenceReview.candidateVersion' "$work/preview-bank-statement-3.json")

./planfi --db "$work/household.sqlite" ops import-bank-statement <<JSON
{
  "destination": "checking",
  "accountId": "0001",
  "bankId": "110",
  "csvMapping": {
    "referencePolicy": "review_missing",
    "currency": "USD",
    "dateFormat": "YYYY-MM-DD",
    "dateColumn": "Date",
    "payeeColumn": "Payee",
    "amountColumn": "Amount"
  },
  "statement": "Date,Payee,Amount\n2026-01-05,Market,-10.00\n2026-01-06,Refund,4.00\n",
  "csvReferences": {
    ${early_row1_token}: {
      "action": "match",
      "fitId": "MARKET-B",
      "candidateVersion": ${refreshed_row1_version}
    },
    ${early_row2_token}: {
      "action": "new",
      "fitId": "REFUND",
      "candidateVersion": ${early_row2_version}
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<JSON
{
  "destination": "checking",
  "accountId": "0001",
  "bankId": "110",
  "csvMapping": {
    "referencePolicy": "review_missing",
    "currency": "USD",
    "dateFormat": "YYYY-MM-DD",
    "dateColumn": "Date",
    "payeeColumn": "Payee",
    "amountColumn": "Amount"
  },
  "statement": "Date,Payee,Amount\n2026-01-05,Market,-10.00\n2026-01-06,Refund,4.00\n",
  "csvReferences": {
    ${early_row1_token}: {
      "action": "match",
      "fitId": "MARKET-B",
      "candidateVersion": ${refreshed_row1_version}
    },
    ${early_row2_token}: {
      "action": "new",
      "fitId": "REFUND",
      "candidateVersion": ${early_row2_version}
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "destination": "checking",
  "accountId": "0001",
  "bankId": "110",
  "csvMapping": {
    "referencePolicy": "review_missing",
    "currency": "USD",
    "dateFormat": "YYYY-MM-DD",
    "dateColumn": "Date",
    "payeeColumn": "Payee",
    "amountColumn": "Amount"
  },
  "statement": "Date,Payee,Amount\n2026-01-05,Market,-10.00\n2026-01-05,Market,-10.00\n"
}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "destination": "checking",
  "accountId": "0001",
  "bankId": "110",
  "csvMapping": {
    "referencePolicy": "review_missing",
    "currency": "USD",
    "dateFormat": "YYYY-MM-DD",
    "dateColumn": "Date",
    "payeeColumn": "Payee",
    "amountColumn": "Amount"
  },
  "statement": "Date,Payee,Amount\n2026-01-05,Market,-10.00\n2026-01-06,Refund,4.00\n"
}
JSON

./planfi --db "$work/household.sqlite" ops budget-month <<'JSON'
{"month": "2026-01"}
JSON

./planfi --db "$work/household.sqlite" ops preview-bank-statement > "$work/preview-bank-statement-4.json" <<'JSON'
{
  "destination": "checking",
  "accountId": "0001",
  "bankId": "110",
  "csvMapping": {
    "referencePolicy": "review_missing",
    "currency": "USD",
    "dateFormat": "YYYY-MM-DD",
    "dateColumn": "Date",
    "payeeColumn": "Payee",
    "amountColumn": "Amount",
    "referenceColumn": "Reference"
  },
  "statement": "Date,Payee,Amount,Reference\n2026-01-05,Market,-10.00,ISSUER-100\n"
}
JSON
issuer_row1_version=$(jq -c '.rows[0].referenceReview.candidateVersion' "$work/preview-bank-statement-4.json")
issuer_row_token=$(jq -c '.rows[0].referenceReview.rowToken' "$work/preview-bank-statement-4.json")

./planfi --db "$work/household.sqlite" ops budget-month <<'JSON'
{"month": "2026-01"}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<JSON
{
  "destination": "checking",
  "accountId": "0001",
  "bankId": "110",
  "csvMapping": {
    "referencePolicy": "review_missing",
    "currency": "USD",
    "dateFormat": "YYYY-MM-DD",
    "dateColumn": "Date",
    "payeeColumn": "Payee",
    "amountColumn": "Amount",
    "referenceColumn": "Reference"
  },
  "statement": "Date,Payee,Amount,Reference\n2026-01-05,Market,-10.00,ISSUER-100\n",
  "csvReferences": {
    ${issuer_row_token}: {
      "action": "match",
      "fitId": "MARKET-B",
      "candidateVersion": ${issuer_row1_version}
    }
  }
}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "destination": "checking",
  "accountId": "0001",
  "bankId": "110",
  "csvMapping": {
    "referencePolicy": "review_missing",
    "currency": "USD",
    "dateFormat": "YYYY-MM-DD",
    "dateColumn": "Date",
    "payeeColumn": "Payee",
    "amountColumn": "Amount"
  },
  "statement": "Date,Payee,Amount\n2026-01-05,Market,-10.00\n2026-01-05,Market,-10.00\n"
}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "destination": "checking",
  "accountId": "0001",
  "bankId": "110",
  "csvMapping": {
    "referencePolicy": "review_missing",
    "currency": "USD",
    "dateFormat": "YYYY-MM-DD",
    "dateColumn": "Date",
    "payeeColumn": "Payee",
    "amountColumn": "Amount"
  },
  "statement": "Date,Payee,Amount\n2026-01-05,Market,-10.00\n2026-01-06,Refund,4.00\n"
}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "destination": "checking",
  "accountId": "0001",
  "bankId": "110",
  "csvMapping": {
    "referencePolicy": "review_missing",
    "currency": "USD",
    "dateFormat": "YYYY-MM-DD",
    "dateColumn": "Date",
    "payeeColumn": "Payee",
    "amountColumn": "Amount",
    "referenceColumn": "Reference"
  },
  "statement": "Date,Payee,Amount,Reference\n2026-01-05,Market,-10.00,ISSUER-100\n"
}
JSON

./planfi --db "$work/household.sqlite" ops budget-month <<'JSON'
{"month": "2026-01"}
JSON

./planfi --db "$work/household.sqlite" ops finish-bank-reconciliation <<'JSON'
{
  "destination": "checking",
  "opening": {"date": "2026-01-01", "amount": {"currency": "USD", "amount": "1000.00"}},
  "date": "2026-01-31",
  "bankClose": {"currency": "USD", "amount": "984.00"}
}
JSON
```

## Try the other issuer decisions

Start again with a fresh temporary household for each comparison. The final issuer review above matches the existing second purchase. If a third receipt confirms a separate purchase, use `new` and `ISSUER-100` for that row after preview. The close becomes $974.00 with four entries. To try an ID collision, use `ISSUER-100` for the second purchase throughout setup. In the final review, match that ID for a duplicate or use `new` with an unused ID such as `MARKET-C` for a separate purchase. Read the row token and candidate version from each new preview.
