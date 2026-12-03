"""Run the reviewed-identity example with the original bank exports in disposable households."""
import argparse
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def example(binary, first, overlap, identified, local_reference, issuer_action):
    candidates = sorted(["MARKET-A", local_reference])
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

        def review(request, expected, choices, requires_new_fit_id=False):
            preview = op("preview-bank-statement", request)
            assert not preview["ready"] and len(choices) == len(preview["rows"])
            selections = {}
            for row, candidates, (action, fit_id) in zip(preview["rows"], expected, choices):
                evidence = row["referenceReview"]
                assert evidence.get("requiresNewFitId", False) == requires_new_fit_id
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
        choice = review(original, [[], []], [("new", "MARKET-A"), ("new", local_reference)])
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
        choice = review(followup, [candidates, []], [("match", local_reference), ("new", "REFUND")])
        assert [r["status"] for r in op("import-bank-statement", choice)["rows"]] == ["duplicate", "new"]
        for request in [choice, original, followup]:
            assert all(r["status"] == "duplicate" for r in op("import-bank-statement", request)["rows"])
        assert cash() == "984.00"
        # A later bank-issued reference could describe a saved receipt or a third purchase.
        issuer = {**account, "csvMapping": {**mapping, "referenceColumn": "Reference"},
                  "statement": identified.read_bytes().decode("utf-8")}
        same_id = local_reference == "ISSUER-100"
        if issuer_action == "match":
            selection, expected_status, closing, count = local_reference, "duplicate", "984.00", 3
        else:
            # The bank ID is already in use when the local name happens to be identical.
            selection = "MARKET-C" if same_id else "ISSUER-100"
            expected_status, closing, count = "new", "974.00", 4
        choice = review(issuer, [candidates], [(issuer_action, selection)], requires_new_fit_id=same_id)
        assert cash() == "984.00"
        assert op("import-bank-statement", choice)["rows"][0]["status"] == expected_status
        for request in [original, followup, issuer]:
            assert all(row["status"] == "duplicate" for row in op("import-bank-statement", request)["rows"])
        assert cash() == closing
        close = op("finish-bank-reconciliation", {"destination": "checking", "opening": opening,
                   "date": "2026-01-31", "bankClose": {"currency": "USD", "amount": closing}})
        assert close["status"] == "reconciled" and len(close["selected"]) == count
        print(f"Household ID {local_reference}, issuer decision {issuer_action}: two purchases $980.00, with refund $984.00; "
              f"reconciled ${closing} ({count} entries).")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for key in ["binary", "first", "overlap", "identified"]:
        parser.add_argument(key, type=Path)
    args = parser.parse_args()
    for local_reference in ["MARKET-B", "ISSUER-100"]:
        for action in ["match", "new"]:
            example(args.binary, args.first, args.overlap, args.identified, local_reference, action)
