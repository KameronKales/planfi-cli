"""Compare a quoted mortgage premium, extra principal and effective cancellation."""
import argparse
from copy import deepcopy
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def compare(cli, fixture):
    def call(name, data):
        p = subprocess.run([cli, "--db", db, "--json", "ops", name], input=json.dumps(data),
                           capture_output=True, text=True)
        if p.returncode:
            raise ValueError(p.stdout or p.stderr)
        return json.loads(p.stdout)["result"]

    def amount(value):
        return {"currency": "USD", "amount": value}

    output = {}
    with TemporaryDirectory() as directory:
        db = str(Path(directory) / "example.sqlite")
        for name, extra, approval in [("standard", "0.00", None), ("extra", "500.00", None),
                                      ("confirmed", "500.00", 3), ("withoutPremium", "0.00", None)]:
            query = deepcopy(fixture)
            loan = query["plan"]["realEstate"][0]["mortgage"]
            loan["extraMonthlyPayment"] = amount(extra)
            if name == "withoutPremium":
                del loan["privateMortgageInsurance"]
            elif approval:
                loan["privateMortgageInsurance"]["firstUnbilledAfterApproval"] = approval
            call("create-scenario", {"scenario": name, "plan": query["plan"]})
            saved = call("get-scenario", {"scenario": name})
            rows = call("forecast", {"plan": saved["plan"], "months": 6})
            direct = call("forecast", query)
            assert rows == direct
            first = rows[1]
            result = {"firstMonthCash": first["cash"]["amount"], "principal": first["debtBalance"]["amount"]}
            if name != "withoutPremium":
                record = [row["privateMortgageInsurance"][0] for row in rows[1:]]
                result.update(firstPaymentPI=record[0]["principalAndInterestPaid"]["amount"],
                              premium=[r["premiumDue"]["amount"] for r in record],
                              firstEligible=record[-1]["firstEligiblePayment"], scheduled78=record[-1]["scheduled78Payment"],
                              status=[r["status"] for r in record])
            output[name] = result
    assert output["standard"]["firstMonthCash"] == "9019.73" and output["standard"]["firstEligible"] == 3
    assert output["extra"]["firstMonthCash"] == "8519.73" and output["extra"]["firstEligible"] == 2
    assert output["standard"]["principal"] == output["withoutPremium"]["principal"] == "80505.73"
    assert output["withoutPremium"]["firstMonthCash"] == "9100.73"
    for name in ("standard", "extra"):
        assert output[name]["premium"] == ["81.00"] * 5 + ["0.00"]
        assert output[name]["scheduled78"] == 6 and output[name]["status"][-1] == "automatic_78"
    assert output["confirmed"]["premium"] == ["81.00"] * 2 + ["0.00"] * 4
    assert output["confirmed"]["status"][2] == "approved"
    return output


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("cli", type=Path)
    parser.add_argument("fixture", type=Path, nargs="?", default=Path(__file__).with_name("mortgage-insurance.json"))
    args = parser.parse_args()
    print(json.dumps(compare(args.cli.resolve(), json.loads(args.fixture.read_text())), indent=2))
