"""Exercise synthetic cash and retirement boundary cases with a standalone PlanFi binary."""
import argparse
import json
import subprocess
from decimal import Decimal, localcontext
from pathlib import Path
from tempfile import TemporaryDirectory


def dollars(value):
    return {"currency": "USD", "amount": f"{value:.2f}"}


def expect(label, actual, expected):
    if actual != expected:
        raise ValueError(f"{label}: expected {expected!r}, got {actual!r}")


def cash_calendar(call):
    for payday in (3, 15):
        entries = []
        for name, kind, day, amount in [("rent", "expense", 5, 1200), ("pay", "income", payday, 1500)]:
            entries.append({"id": name, "name": name, "kind": kind, "amount": dollars(amount),
                            "frequency": "once", "startDate": f"2030-01-{day:02}"})
        request = {"month": "2030-01", "reserveFloor": dollars(500), "entries": entries,
                   "openingCash": {"date": "2030-01-01", "amount": dollars(1000)}}
        report = call(["ops", "project-cash-calendar"], request)
        expect("January days", len(report["days"]), 31)
        for day, row in enumerate(report["days"], 1):
            date = f"2030-01-{day:02}"
            balance = 1000 + (1500 if day >= payday else 0) - (1200 if day >= 5 else 0)
            expect("date", row["date"], date)
            expect(f"payday {payday}, {date}", row["closing"], {"status": "known", "value": dollars(balance)})
        reserve = report["reserve"]
        expect("days below reserve", reserve["daysBelow"], max(0, payday - 5))
        if payday == 15:
            breach, = reserve["breaches"]
            expect("reserve gap", breach["peakGap"], dollars(700))
            expect("recovery", breach["recoveredOn"], "2030-01-15")
        else:
            expect("early payday breaches", reserve["breaches"], [])
    print("Budget: both payday schedules matched every daily close and reserve duration.")


def withdrawal_order(call):
    account = {"monthlyContribution": dollars(0), "annualAppreciationRate": 0}
    for opening, withdrawal in ((100000, 0), (100000, 1000), (24000, 1000)):
        for returns in ([-0.20, 0.25], [0.25, -0.20]):
            plan = {"age": 65, "retirementAge": 65, "years": 2, "lifeExpectancy": 90,
                    "desiredAnnualSpend": dollars(12 * withdrawal), "safeWithdrawalRate": 0.04,
                    "inflationRate": 0, "cash": {**account, "initialValue": dollars(0)},
                    "stocks": {**account, "initialValue": dollars(opening), "annualReturns": returns}}
            rows = call(["ops", "forecast"], {"months": 24, "plan": plan})
            expect("row count", len(rows), 25)
            balance = Decimal(opening)
            first_shortfall = None
            for month, row in enumerate(rows):
                if month:
                    annual = Decimal(str(returns[(month - 1) // 12]))
                    available = balance * (1 + annual) ** (Decimal(1) / 12)
                    funded = min(available, withdrawal)
                    unmet = withdrawal - funded
                    balance = available - funded
                    label = f"opening {opening}, {returns}, draw {withdrawal}, month {month}"
                    spending = row["retirementSpending"]
                    expect(f"{label} funded", spending["funded"], dollars(funded))
                    expect(f"{label} unmet", spending["unmet"], dollars(unmet))
                    if unmet >= Decimal("0.005") and first_shortfall is None:
                        first_shortfall = month
                expect("row month", row["month"], month)
                expect(f"{returns}, draw {withdrawal}, month {month}", row["netWorth"], dollars(balance))
            month_label = first_shortfall if first_shortfall is not None else "none"
            print(f"Invest: opening USD {opening}, monthly draw USD {withdrawal}, returns {returns}: "
                  f"closing USD {balance:.2f}, first unpaid month {month_label}.")


def historical_median(call, scratch):
    market = scratch / "market.json"
    market.write_text(json.dumps({"monthlyReturns": [0, 0, -1], "yearlyDates": ["2000-01-01"]}))
    request = {"retirementBalance": 200, "annualSpending": 1200,
               "currentAge": 65, "lifeExpectancy": 65 + 2 / 12}
    report = call(["invest", "backtest", "-market", str(market), "-"], request)
    expect("funded months", [row["monthsFunded"] for row in report["scenarios"]], [2, 1])
    expect("median funded months", 12 * report["medianYearsLasted"], 1.5)
    print("History: two complete windows funded two and one months; the median was 1.5 months.")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    args = parser.parse_args()
    binary = args.binary.resolve()
    with TemporaryDirectory() as directory, localcontext() as context:
        scratch = Path(directory)
        context.prec = 48

        def call(command, request):
            output = subprocess.check_output([str(binary), "--db", str(scratch / "trial.sqlite"),
                                              "--json", *command], input=json.dumps(request),
                                             text=True, cwd=scratch, timeout=60)
            response = json.loads(output)
            expect("successful operation", response["ok"], True)
            return response["result"]

        print(subprocess.check_output([str(binary), "version"], cwd=scratch, text=True).strip())
        cash_calendar(call)
        withdrawal_order(call)
        historical_median(call, scratch)


if __name__ == "__main__":
    main()
