"""Run the reviewed-identity example with the original bank exports in two disposable households."""
import argparse
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def example(binary, first, overlap, identified, issuer_action):
    opening = {"date": "2026-01-01", "amount": {"currency": "USD", "amount": "1000.00"}}
    mapping = dict(referencePolicy="review_missing", currency="USD", dateFormat="YYYY-MM-DD",
                   dateColumn="Date", payeeColumn="Payee", amountColumn="Amount")
    account = dict(destination="checking", accountId="0001", bankId="110", csvMapping=mapping)
    with TemporaryDirectory() as home:
        def op(name, request):
            cmd = [str(binary.resolve()), "--db", str(Path(home) / "book.sqlite"), "--json", "ops", name]
            return json.loads(subprocess.check_output(cmd, input=json.dumps(request).encode()))["result"]

        def cash():
            return op("budget-month", {"month": "2026-01"})["closing"]["value"]["amount"]

        def review(request, expected, choices):
            preview = op("preview-bank-statement", request)
            assert not preview["ready"] and len(choices) == len(preview["rows"])
            selections = {}
            for row, candidates, (action, fit_id) in zip(preview["rows"], expected, choices):
                evidence = row["referenceReview"]
                assert row["status"] == "needs-reference" and evidence["candidateFitIds"] == candidates
                selections[evidence["rowToken"]] = dict(action=action, fitId=fit_id,
                                                         candidateVersion=evidence["candidateVersion"])
            return {**request, "csvReferences": selections}

        op("set-opening-cash", opening)
        original = {**account, "statement": first.read_bytes().decode("utf-8")}
        followup = {**account, "statement": overlap.read_bytes().decode("utf-8")}
        # These choices were prepared before the other export arrived.
        early_choice = review(followup, [[], []], [("new", "MARKET-C"), ("new", "REFUND")])
        # The household has a receipt for each $10 purchase. Both are real.
        choice = review(original, [[], []], [("new", "MARKET-A"), ("new", "MARKET-B")])
        assert cash() == "1000.00"
        assert [r["status"] for r in op("import-bank-statement", choice)["rows"]] == ["new", "new"]
        assert cash() == "980.00"
        try:
            op("import-bank-statement", early_choice)
        except subprocess.CalledProcessError as error:
            failure = json.loads(error.output)
            assert not failure["ok"] and "candidateVersion" in failure["error"]["message"], failure
        else:
            raise AssertionError("A stale approval should require another preview")
        assert cash() == "980.00"
        # The household identifies the overlapping row as the second receipt.
        choice = review(followup, [["MARKET-A", "MARKET-B"], []], [("match", "MARKET-B"), ("new", "REFUND")])
        assert [r["status"] for r in op("import-bank-statement", choice)["rows"]] == ["duplicate", "new"]
        for request in [choice, original, followup]:
            assert all(r["status"] == "duplicate" for r in op("import-bank-statement", request)["rows"])
        assert cash() == "984.00"
        # A later bank-issued reference could describe a saved receipt or a third purchase.
        issuer = {**account, "csvMapping": {**mapping, "referenceColumn": "Reference"},
                  "statement": identified.read_bytes().decode("utf-8")}
        if issuer_action == "match":
            selection, expected_status, closing, count = "MARKET-B", "duplicate", "984.00", 3
        else:
            selection, expected_status, closing, count = "ISSUER-100", "new", "974.00", 4
        choice = review(issuer, [["MARKET-A", "MARKET-B"]], [(issuer_action, selection)])
        assert cash() == "984.00"
        assert op("import-bank-statement", choice)["rows"][0]["status"] == expected_status
        assert op("import-bank-statement", issuer)["rows"][0]["status"] == "duplicate"
        assert cash() == closing
        close = op("finish-bank-reconciliation", {"destination": "checking", "opening": opening,
                   "date": "2026-01-31", "bankClose": {"currency": "USD", "amount": closing}})
        assert close["status"] == "reconciled" and len(close["selected"]) == count
        print(f"Issuer decision {issuer_action}: two purchases $980.00, with refund $984.00; "
              f"reconciled ${closing} ({count} entries).")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for key in ["binary", "first", "overlap", "identified"]:
        parser.add_argument(key, type=Path)
    args = parser.parse_args()
    for action in ["match", "new"]:
        example(args.binary, args.first, args.overlap, args.identified, action)
