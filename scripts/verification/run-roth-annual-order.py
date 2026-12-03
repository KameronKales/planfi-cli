"""Verify year-wide Roth classification and the conversion's actual posting date."""
import argparse
import json
from pathlib import Path
import subprocess
import tempfile


def exercise(cli, fixture):
    request = json.loads(Path(fixture).read_text())
    plan = request["plan"]
    case = {}
    with tempfile.TemporaryDirectory() as work:
        def run(op, payload):
            reply = subprocess.run([cli, "--db", Path(work) / "household.sqlite", "--json", "ops", op],
                                   input=json.dumps(payload), text=True, capture_output=True, check=True)
            return json.loads(reply.stdout)["result"]

        for funded, earnings in [("100.00", "0.00"), ("40.00", "60.00"), ("0.00", "100.00")]:
            plan["householdRmd"]["accounts"][0]["priorDecemberBalance"]["amount"] = funded
            full = run("forecast", {"plan": plan, "months": 12})
            assert run("forecast", {"plan": plan, "months": 1}) == full[:2]
            january, december = full[1]["rmd"], full[12]["rmd"]
            draw = january["orderedDraws"][0]
            tax = draw["rothTaxation"]
            layers = tax.get("conversionLayers", [])
            recapture = layers[0]["recapturePrincipal"]["amount"] if layers else "0.00"
            assert recapture == funded and tax["taxableEarnings"]["amount"] == earnings
            assert draw["gross"]["amount"] == "100.00" and draw["net"]["amount"] == "90.00"
            assert tax["additionalTax"]["amount"] == "10.00"
            assert january["rothAccounts"][1]["balance"]["amount"] == "0.00"
            assert december["rothAccounts"][1]["credited"]["amount"] == funded
            assert december["rothAccounts"][1]["balance"]["amount"] == funded
            assert sum(float(row["rmd"]["orderedDraws"][0]["gross"]["amount"]) for row in full) == 100
            case[funded] = {"januaryConversionPrincipal": recapture, "januaryTaxableEarnings": earnings,
                            "januaryAdditionalTax": "10.00", "januaryNetSpending": "90.00",
                            "decemberActualConversion": funded}
    return case


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("cli", type=Path)
    parser.add_argument("fixture", type=Path)
    args = parser.parse_args()
    print(json.dumps(exercise(args.cli.resolve(), args.fixture), indent=2))
