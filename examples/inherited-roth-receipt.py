"""Project an inherited Roth receipt and the plan's documented payments to a successor or trust."""
import argparse
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def usd(amount):
    return {"currency": "USD", "amount": f"{amount:.2f}"}


def household(recipient, birth, original_death, clock, balance, basis):
    participant_birth = "1950-02-01"
    terms = {"participantId": "Pat", "participantBirthDate": participant_birth, "deathDate": original_death,
             "recipientClass": recipient, "planAtDeath": "all_roth"}
    roth = {"openingBalance": usd(balance), "openingBasis": usd(basis), "firstContributionYear": clock,
            "inPlanRollovers": [], "beneficiary": terms}
    account = {"id": "inherited-plan", "ownerId": "Elm Trust" if recipient == "trust" else "Cedar",
               "birthDate": birth, "employment": "former", "employer": "Example Sponsor",
               "kind": "401k", "openingBalance": usd(balance), "annualReturn": 0, "designatedRoth": roth}
    asset = {"initialValue": usd(0), "monthlyContribution": usd(0), "annualAppreciationRate": 0}
    plan = {"age": 36, "retirementAge": 80, "years": 10, "lifeExpectancy": 95,
            "desiredAnnualSpend": usd(0), "safeWithdrawalRate": 0.04, "inflationRate": 0,
            "cash": asset, "stocks": asset, "householdBenefits": {"firstCalendarYear": 2026,
            "ordinaryMarginalRate": 0.12, "accounts": [account]}}
    return plan, account, terms


def direct_plan():
    direct, account, terms = household("individual", "1990-01-01", "2026-05-08", 2024, 0, 0)
    terms.update(election="ten_year", receipt={"date": "2026-06-15", "value": usd(10000), "basis": usd(8000)})
    account["events"] = [{"year": 2026, "month": 7, "rothCashPayout": {
        "amount": usd(1000), "planAccess": "beneficiary"}}]
    return direct


def snapshot(row):
    account = row["benefits"]["accounts"][0]
    beneficiary = account["designatedRoth"]["beneficiary"]
    return {
        "rothBalance": account["balance"]["amount"], "cash": row["cash"]["amount"],
        "netWorth": row["netWorth"]["amount"], "taxable": account["taxable"]["amount"],
        "incomeTax": account["tax"]["amount"], "additionalTax": account["penalty"]["amount"],
        **{key: beneficiary[key] for key in ("taxRecipient", "recipientId") if key in beneficiary},
    }


def compare(binary, directory):
    def run(operation, request):
        args = [str(binary), "--db", str(directory / "example.sqlite"), "--json", "ops", operation]
        proc = subprocess.run(args, input=json.dumps(request), text=True, capture_output=True, timeout=30)
        if proc.returncode:
            raise RuntimeError(f"{operation}: {proc.stdout or proc.stderr}")
        return json.loads(proc.stdout)["result"]

    def forecast(name, plan, months):
        rows = run("forecast", {"plan": plan, "months": months})
        run("create-scenario", {"scenario": name, "plan": plan})
        receipt = run("saved-forecast-receipt", {"scenario": name, "months": months})
        assert run("replay-forecast", receipt) == rows
        return rows

    direct = direct_plan()
    received = forecast("june-receipt", direct, 7)
    for row in received[:6]:
        assert row["cash"] == row["netWorth"] == usd(0)
        assert row["benefits"]["accounts"][0]["balance"] == usd(0)
    june, july = received[6], received[7]
    june_account = june["benefits"]["accounts"][0]
    receipt = june_account["designatedRoth"]["beneficiary"]
    assert receipt["receivedValue"] == usd(10000) and receipt["receivedBasis"] == usd(8000)
    assert june["netWorth"] == usd(10000) and june["cash"] == june_account["taxable"] == june_account["tax"] == usd(0)
    july_account = july["benefits"]["accounts"][0]
    payout = july_account["designatedRoth"]["payout"]
    assert payout["gross"] == usd(1000) and payout["basisReturned"] == usd(800)
    assert payout["taxableEarnings"] == usd(200) and july_account["tax"] == usd(24)
    assert payout["additionalTax"] == usd(0) and july["cash"] == usd(976)
    assert july_account["balance"] == usd(9000) and july["netWorth"] == usd(9976)

    with_unpaid_minimum = direct_plan()
    with_unpaid_minimum["years"] = 1
    terms = with_unpaid_minimum["householdBenefits"]["accounts"][0]["designatedRoth"]["beneficiary"]
    terms.update(participantBirthDate="1944-01-01", planAtDeath="mixed_after_rbd",
                 requiredBeginningDate="2015-04-01")
    terms["receipt"]["deathYearUnpaidMinimum"] = usd(1200)
    year_end = forecast("unpaid-participant-minimum", with_unpaid_minimum, 12)
    year_end_account = year_end[12]["benefits"]["accounts"][0]
    obligation = year_end_account["designatedRoth"]["beneficiary"]
    assert obligation["deathYearRequired"] == obligation["deathYearSatisfied"] == usd(1200)
    assert obligation["annualRequired"] == usd(0)
    assert year_end_account["designatedRoth"]["payout"]["gross"] == usd(200)
    assert year_end[12]["cash"] == usd(1171.20) and year_end_account["balance"] == usd(8800)

    successor, _, terms = household("successor", "1990-01-01", "2021-03-02", 2018, 10000, 8000)
    terms.update(election="administrator_schedule", administratorSchedule={
        "rule": "original_ten_year", "deadlineYear": 2031, "taxRecipient": "individual",
        "priorBeneficiaryId": "First", "priorBeneficiaryDeathDate": "2025-12-15"})
    terms["planAllocatedMinimums"] = [
        {"year": year, "amount": usd(125 if year == 2026 else 0)} for year in range(2026, 2031)
    ]
    successor_rows = forecast("successor", successor, 72)
    assert successor_rows[12]["cash"] == usd(125) and successor_rows[12]["benefits"]["accounts"][0]["taxable"] == usd(0)
    assert successor_rows[71]["benefits"]["accounts"][0]["balance"] == usd(9875)
    assert successor_rows[72]["cash"] == usd(10000) and successor_rows[72]["benefits"]["accounts"][0]["balance"] == usd(0)

    trust, _, terms = household("trust", "1950-02-01", "2025-12-02", 2024, 10000, 8000)
    terms.update(election="administrator_schedule",
                 administratorSchedule={"rule": "life_expectancy", "taxRecipient": "fiduciary"},
                 planAllocatedMinimums=[{"year": 2026, "amount": usd(250)}])
    trust["years"] = 1
    trust_rows = forecast("elm-trust", trust, 12)
    trust_closing = trust_rows[12]["benefits"]["accounts"][0]
    trust_tax = trust_closing["designatedRoth"]["beneficiary"]
    assert trust_tax["taxRecipient"] == "fiduciary" and trust_tax["recipientId"] == "Elm Trust"
    assert trust_closing["balance"] == usd(9750) and trust_closing["taxable"] == usd(50)
    assert trust_closing["tax"] == usd(6) and trust_rows[12]["cash"] == usd(244)
    return {"individual": {"2026-05": snapshot(received[5]),
                           "2026-06": {**snapshot(june), "receivedValue": receipt["receivedValue"]["amount"],
                                       "receivedBasis": receipt["receivedBasis"]["amount"]},
                           "2026-07": {**snapshot(july), "basisReturned": payout["basisReturned"]["amount"]}},
            "unpaidParticipantMinimum": {"2026-12": {**snapshot(year_end[12]),
                "deathYearRequired": obligation["deathYearRequired"]["amount"],
                "beneficiaryAnnualRequired": obligation["annualRequired"]["amount"]}},
            "successor": {"2026-12": snapshot(successor_rows[12]), "2031-11": snapshot(successor_rows[71]),
                          "2031-12": snapshot(successor_rows[72])},
            "trust": {"2026-12": snapshot(trust_rows[12])}}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    args = parser.parse_args()
    with TemporaryDirectory() as temporary:
        print(json.dumps(compare(args.binary.resolve(), Path(temporary)), indent=2))
