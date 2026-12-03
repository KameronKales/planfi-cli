"""Compare two separately owned HSAs with the public PlanFi forecast."""
import argparse
from copy import deepcopy
import json
from pathlib import Path
import subprocess
import tempfile


def usd(cents):
    return {"currency": "USD", "amount": f"{cents // 100}.{cents % 100:02}"}


def compare(cli, example):
    plan = json.loads(Path(example).read_text())["plan"]
    outcomes = {}
    with tempfile.TemporaryDirectory() as directory:
        def forecast(candidate, months):
            result = subprocess.run(
                [cli, "--db", Path(directory) / "family.sqlite", "--json", "ops", "forecast"],
                input=json.dumps({"plan": candidate, "months": months}), text=True,
                capture_output=True, check=True,
            )
            return json.loads(result.stdout)["result"]

        for name, deposits, employer, older, split in [
            ("equal", (437500, 437500), 0, False, None),
            ("agreed", (600000, 275000), 0, False, 600000),
            ("individual-catchups", (537500, 537500), 0, True, None),
            ("employer-funds-1000", (437500, 437500), 100000, False, None),
        ]:
            candidate = deepcopy(plan)
            benefits = candidate["householdBenefits"]
            if split is not None:
                benefits["spousalHsaAllocation"]["firstSpouseFamilyShare"] = usd(split)
            for i, account in enumerate(benefits["accounts"]):
                if older:
                    account["birthDate"] = "1971-12-31"
                outside = employer if i == 0 else 0
                account["events"][0].update(employee=usd(deposits[i] - outside), employer=usd(outside))
            rows = forecast(candidate, 12)
            assert forecast(candidate, 1) == rows[:2]
            first, last = rows[1], rows[-1]
            for i, room in enumerate(first["benefits"]["hsaContributionRoom"]):
                assert room["limit"] == room["contributed"] == usd(deposits[i])
                assert room["remaining"] == usd(0)
                assert last["benefits"]["accounts"][i]["balance"] == usd(deposits[i])
            assert first["cash"] == last["cash"] == usd(10000000 - sum(deposits) + employer)
            outcomes[name] = {"householdCash": last["cash"]["amount"], "accountBalances":
                              [item["balance"]["amount"] for item in last["benefits"]["accounts"]]}
    return outcomes


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("cli", type=Path)
    parser.add_argument("household", type=Path)
    args = parser.parse_args()
    print(json.dumps(compare(args.cli.resolve(), args.household), indent=2))
