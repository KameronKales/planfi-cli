"""End-to-end integration test for sdk/python/planfi_client.py against a built planfi binary."""
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

sys.path.insert(0, str(Path(__file__).resolve().parent))
from planfi_client import PlanFiClient, PlanFiError, is_known, unwrap_observation, usd


def main() -> None:
    binary = sys.argv[1] if len(sys.argv) > 1 else "planfi"
    with TemporaryDirectory() as work:
        db = Path(work) / "sdk-test.sqlite"
        client = PlanFiClient(binary=binary, db=db)

        # 1. Catalog discovery + standalone forecast + backtest + calculate.
        catalog = client.catalog(domain="forecast")
        names = {op["name"] for op in catalog}
        assert {"forecast", "backtest", "calculate", "replay-forecast"}.issubset(names), names

        req = client.sample("forecast")
        rows = client.forecast(req)
        assert len(rows) == 13 and rows[0]["netWorth"]["amount"] == "30000.00" and rows[12]["netWorth"]["amount"] == "36187.26"

        bt = client.backtest(client.sample("backtest"))
        assert bt["requestedMonths"] == 300 and bt["totalScenarios"] > 0

        calc_sample = client.sample("calculate")
        calc = client.calculate(calc_sample["calculator"], calc_sample["input"])
        assert calc["calculator"] == "mortgage-prepay" and calc["output"]

        # 2. Saved household: opening cash, entry, link, receipt, replay, household-state.
        state0 = client.household_state()
        client.call("set-opening-cash", {"date": "2026-01-01", "amount": usd("1250.00")})
        client.call("save-entry", {
            "entry": {
                "id": "internet", "name": "Internet", "kind": "expense",
                "frequency": "monthly", "startDate": "2026-01-05", "amount": usd("50.00"),
            }
        })
        plan = req["plan"] if "plan" in req else req
        created = client.call("create-scenario", {"scenario": "sample", "plan": plan})
        client.call("use-budget-cash", {"scenario": "sample", "action": "link", "revision": created["revision"], "month": "2026-01"})
        receipt = client.call("saved-forecast-receipt", {"scenario": "sample", "months": 12})
        replayed = client.call("replay-forecast", receipt)
        assert replayed == receipt["rows"]
        assert replayed[0]["cash"]["amount"] == "1200.00"

        month = client.call("budget-month", {"month": "2026-01"})
        assert is_known(month["closing"]) and unwrap_observation(month["closing"])["amount"] == "1200.00"

        state1 = client.household_state()
        assert state1["digest"] != state0["digest"] and state1["scenarioRevisions"]["sample"] == 2

        # 3. Structured error + RFC 6901 pointer recovery + leading-dash guard.
        try:
            client.call("set-opening-cash", {"date": "2026-01-01", "amount": usd("10.007")})
            raise AssertionError("expected PlanFiError")
        except PlanFiError as err:
            assert err.code == "invalid_input" and err.pointer == "/amount/amount", (err.code, err.pointer)
        try:
            client.call("--help")
            raise AssertionError("expected PlanFiError for leading dash")
        except PlanFiError as err:
            assert err.code == "invalid_input", err.code

        print("PASS Python SDK end-to-end integration")


if __name__ == "__main__":
    main()
