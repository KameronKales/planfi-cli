"""Run the synthetic staggered retirement decision using PlanFi's public JSON API."""
import json
from pathlib import Path
import subprocess
import sys
import tempfile


def run_case(binary):
    sample = json.loads(subprocess.check_output([binary, "ops", "example", "staggered-retirement"]))
    with tempfile.TemporaryDirectory() as scratch:
        def call(operation, **request):
            command = [binary, "--db", str(Path(scratch) / "case.sqlite"), "--json", "ops", operation]
            response = subprocess.run(command, input=json.dumps(request), capture_output=True, text=True)
            envelope = json.loads(response.stdout)
            if response.returncode or not envelope["ok"]:
                raise RuntimeError(f"{operation}: {envelope}")
            return envelope["result"]

        base = "retire-62-65"
        source = call("create-scenario", scenario=base, plan=sample["plan"])

        def variation(name, edits):
            record = call("fork-scenario", source=base, target=name, revision=source["revision"])
            for path, value in edits.items():
                record = call("edit-scenario", scenario=name, revision=record["revision"], path=path, value=value)
            return call("compare-scenarios", baseline=base, alternative=name, months=sample["months"])["alternative"]

        def usd(amount):
            return {"currency": "USD", "amount": amount}

        return {
            base: call("saved-forecast-summary", scenario=base, months=sample["months"]),
            **{
                f"retire-62-{age}": variation(f"retire-62-{age}", {"earners.1.retirementAge": age})
                for age in (62, 63, 64, 66, 67)
            },
            "steady-returns": variation("steady-returns", {"stocks.annualReturns": []}),
            "loss-in-year-two": variation("loss-in-year-two", {"stocks.annualReturns": [0.035, -0.20]}),
            "no-bridge-premium": variation("no-bridge-premium", {"earners.0.healthCoverageBridge.monthlyPremium": usd("0.00")}),
            "claim-at-67": variation("claim-at-67", {
                "socialSecurity.0.startAge": 67, "socialSecurity.1.startAge": 67,
                "socialSecurity.0.monthlyAmount": usd("1800.00"),
                "socialSecurity.1.monthlyAmount": usd("1600.00"),
            }),
        }


if __name__ == "__main__":
    binary = str(Path(sys.argv[1]).resolve()) if len(sys.argv) > 1 else "planfi"
    print(json.dumps(run_case(binary), indent=2))
