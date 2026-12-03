"""Compare cash paid from a designated Roth 401(k) to its participant and beneficiary."""
import argparse
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def usd(amount):
    return {"currency": "USD", "amount": f"{amount:.2f}"}


def payout(year, month, amount, access):
    return {"year": year, "month": month, "rothCashPayout": {"amount": usd(amount), "planAccess": access}}


def plan_for(recipient):
    roth = {"firstContributionYear": 2024, "openingBalance": usd(10000),
            "openingBasis": usd(8000), "inPlanRollovers": []}
    account = {"id": "workplace-roth", "kind": "401k", "employer": "Example Company", "employment": "former",
               "openingBalance": usd(10000), "annualReturn": 0, "designatedRoth": roth}
    if recipient == "Robin":
        age = 45
        account.update(ownerId="Robin", birthDate="1980-06-15", separationYear=2025,
                       events=[payout(2026, 1, 1000, "separation"), payout(2026, 2, 500, "separation")])
    else:
        age = 36
        roth["beneficiary"] = {"participantId": "Pat", "participantBirthDate": "1960-01-01",
                               "deathDate": "2025-12-02", "recipientClass": "individual",
                               "planAtDeath": "all_roth", "election": "ten_year"}
        account.update(ownerId="Sam", birthDate="1990-01-01",
                       events=[payout(2026, 1, 1000, "beneficiary"), payout(2029, 1, 1000, "beneficiary")])
    other_asset = {"initialValue": usd(0), "monthlyContribution": usd(0), "annualAppreciationRate": 0}
    return {"age": age, "retirementAge": 80, "years": 10, "lifeExpectancy": 95,
            "desiredAnnualSpend": usd(0), "safeWithdrawalRate": 0.04, "inflationRate": 0,
            "cash": other_asset, "stocks": other_asset,
            "householdBenefits": {"firstCalendarYear": 2026, "ordinaryMarginalRate": 0.12, "accounts": [account]}}


def compare(binary, database):
    def run(operation, request):
        proc = subprocess.run([binary, "--db", database, "--json", "ops", operation],
                              input=json.dumps(request), text=True, capture_output=True)
        if proc.returncode:
            raise RuntimeError(f"{operation} failed: {proc.stdout or proc.stderr}")
        return json.loads(proc.stdout)["result"]

    def check_row(row, expected, basis, balance):
        account = row["benefits"]["accounts"][0]
        roth = account["designatedRoth"]
        payment = roth["payout"]
        observed = {"gross": payment["gross"], "basisReturned": payment["basisReturned"], "taxableEarnings": payment["taxableEarnings"],
                    "ordinaryTax": account["tax"], "additionalTax": payment["additionalTax"],
                    "qualified": payment["qualifiedAmount"], "afterTaxProceeds": account["cashChange"]}
        assert list(observed.values()) == [usd(n) for n in expected], (observed, expected)
        assert roth["remainingBasis"] == usd(basis) and roth["balance"] == usd(balance), roth
        assert account["required"] == usd(0), account
        return {**{field: value["amount"] for field, value in observed.items()},
                "remainingBasis": roth["remainingBasis"]["amount"], "remainingBalance": roth["balance"]["amount"]}

    observed = {}
    for person, months in [("Robin", 2), ("Sam", 120)]:
        plan = plan_for(person)
        rows = run("forecast", {"plan": plan, "months": months})
        first = rows[1]["benefits"]["accounts"][0]["designatedRoth"]["payout"]
        assert first["basisReturned"] == usd(800) and first["recaptureAmount"] == usd(0)
        if person == "Robin":
            observed["participant"] = {
                "2026-01": check_row(rows[1], (1000, 800, 200, 24, 20, 0, 956), 7200, 9000),
                "2026-02": check_row(rows[2], (500, 400, 100, 12, 10, 0, 478), 6800, 8500)}
            assert rows[2]["cash"] == usd(1434)
        else:
            observed["beneficiary"] = {
                "2026-01": check_row(rows[1], (1000, 800, 200, 24, 0, 0, 976), 7200, 9000),
                "2029-01": check_row(rows[37], (1000, 800, 0, 0, 0, 1000, 1000), 6400, 8000)}
            # A nonspouse individual inheriting the participant's entirely Roth plan follows this ten-year deadline.
            before = rows[119]["benefits"]["accounts"][0]
            assert before["balance"] == usd(8000) and before["required"] == usd(0)
            observed["beneficiary"]["2035-12"] = check_row(rows[120], (8000, 6400, 0, 0, 0, 8000, 8000), 0, 0)
            obligation = rows[120]["benefits"]["accounts"][0]["designatedRoth"]["beneficiary"]
            assert obligation["deadlineYear"] == 2035
            assert obligation["annualRequired"] == obligation["satisfied"] == usd(8000)
            observed["beneficiary"]["2035-12"]["inheritedDeadlineYear"] = obligation["deadlineYear"]
            assert rows[120]["cash"] == usd(9976)

        name = person.lower()
        run("create-scenario", {"scenario": name, "plan": plan})
        receipt = run("saved-forecast-receipt", {"scenario": name, "months": months})
        assert run("replay-forecast", receipt) == rows
    return observed


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path, help="PlanFi CLI source build with workplace rothCashPayout support")
    args = parser.parse_args()
    with TemporaryDirectory() as work:
        print(json.dumps(compare(args.binary.resolve(), Path(work) / "payouts.sqlite"), indent=2))
