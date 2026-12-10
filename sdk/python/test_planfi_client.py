"""End-to-end integration test for sdk/python/planfi_client.py against a built planfi binary."""
import ast
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory
import typing

sys.path.insert(0, str(Path(__file__).resolve().parent))
from planfi_client import (
    CurrencyAmount,
    PlanFiClient,
    PlanFiError,
    USD,
    is_known,
    unwrap_observation,
    usd,
)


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

        # 4. Generate per-operation Python TypedDict declarations via `planfi ops python <NAME>`.
        unused_db = Path(work) / "unused-python-types.sqlite"
        sample_ops = [
            "forecast",
            "set-opening-cash",
            "budget-records",
            "portfolio-performance",
            "compare-roth-conversions",
            "compare-debt-payoff",
            "compare-mortgage-refinance",
            "household-currency-report",
        ]
        for op_name in sample_ops:
            proc = subprocess.run(
                [str(binary), "--db", str(unused_db), "ops", "python", op_name],
                capture_output=True,
                text=True,
                encoding="utf-8",
                check=True,
            )
            src = proc.stdout
            ast.parse(src, filename=f"{op_name}.py")
            ns: dict[str, object] = {}
            exec(compile(src, f"{op_name}.py", "exec"), ns)
            assert {"Request", "Result", "Response"}.issubset(ns), op_name
            if "USD" in ns:
                assert ns["USD"].__required_keys__ == USD.__required_keys__, op_name  # type: ignore[attr-defined]
                assert ns["USD"].__optional_keys__ == USD.__optional_keys__, op_name  # type: ignore[attr-defined]
            if "CurrencyAmount" in ns:
                assert ns["CurrencyAmount"].__required_keys__ == CurrencyAmount.__required_keys__, op_name  # type: ignore[attr-defined]
                assert ns["CurrencyAmount"].__optional_keys__ == CurrencyAmount.__optional_keys__, op_name  # type: ignore[attr-defined]

        # 4b. Generate bundled Python TypedDict declarations via `-all` and `-domain quotes`.
        full_catalog = {op["name"] for op in client.catalog()}
        quotes_catalog = {op["name"] for op in client.catalog(domain="quotes")}
        for label, extra_args, expected_names in [
            ("all.py", ["-all"], full_catalog),
            ("quotes.py", ["-domain", "quotes"], quotes_catalog),
        ]:
            proc = subprocess.run(
                [str(binary), "--db", str(unused_db), "ops", "python", *extra_args],
                capture_output=True,
                text=True,
                encoding="utf-8",
                check=True,
            )
            src = proc.stdout
            ast.parse(src, filename=label)
            ns = {}
            exec(compile(src, label, "exec"), ns)
            assert {
                "ErrorDetail",
                "SuccessResponse",
                "ErrorResponse",
                "OperationResponse",
                "OperationSpec",
                "OperationMap",
                "OperationName",
            }.issubset(ns), label
            assert ns["ErrorDetail"].__required_keys__ == frozenset({"code", "message"}), label  # type: ignore[attr-defined]
            assert ns["ErrorDetail"].__optional_keys__ == frozenset({"path", "pointer", "source", "line", "column"}), label  # type: ignore[attr-defined]
            assert ns["ListQuotesRequest"].__optional_keys__ == frozenset({"symbols"}), label  # type: ignore[attr-defined]
            assert ns["ListQuotesRequest"].__required_keys__ == frozenset(), label  # type: ignore[attr-defined]
            op_hints = typing.get_type_hints(ns["OperationMap"], globalns=ns, localns=ns, include_extras=True)
            assert set(op_hints.keys()) == expected_names, (label, set(op_hints.keys()) ^ expected_names)
            assert ns["OperationMap"].__required_keys__ == frozenset(expected_names), label  # type: ignore[attr-defined]
            assert set(typing.get_args(ns["OperationName"])) == expected_names, label
            if "USD" in ns:
                assert ns["USD"].__required_keys__ == USD.__required_keys__, label  # type: ignore[attr-defined]
                assert ns["USD"].__optional_keys__ == USD.__optional_keys__, label  # type: ignore[attr-defined]
            if "CurrencyAmount" in ns:
                assert ns["CurrencyAmount"].__required_keys__ == CurrencyAmount.__required_keys__, label  # type: ignore[attr-defined]
                assert ns["CurrencyAmount"].__optional_keys__ == CurrencyAmount.__optional_keys__, label  # type: ignore[attr-defined]
            if label == "all.py":
                assert {"Plan", "USD", "CurrencyAmount"}.issubset(ns), label
            else:
                assert "Plan" not in ns and "CurrencyAmount" not in ns, label
        assert not unused_db.exists(), "ops python must not create household database"

        print("PASS Python SDK end-to-end integration")


if __name__ == "__main__":
    main()
