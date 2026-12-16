"""End-to-end integration test for sdk/python/planfi_client.py against a built planfi binary."""
import ast
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory
import time
import typing

sys.path.insert(0, str(Path(__file__).resolve().parent))
from planfi_client import (
    CurrencyAmount,
    CurrencyValue,
    OperationAccess,
    PlanFiClient,
    PlanFiError,
    USD,
    UnitPrice,
    currency_amount,
    is_known,
    unit_price,
    unwrap_observation,
    usd,
)


def main() -> None:
    binary = sys.argv[1] if len(sys.argv) > 1 else "planfi"
    with TemporaryDirectory() as work:
        db = Path(work) / "sdk-test.sqlite"
        client = PlanFiClient(binary=binary, db=db)

        # 1. Discovery: version(), has_operation(), schema(..., result=True), PLANFI_BIN, catalog().
        ver = client.version()
        assert isinstance(ver, str) and len(ver) > 0, ver
        assert client.has_operation("forecast") is True
        assert client.has_operation("nonexistent") is False
        assert client.has_operation("--help") is False

        result_schema = client.schema("forecast", result=True)
        assert isinstance(result_schema.get("$schema"), str), result_schema
        assert isinstance(result_schema.get("$id"), str), result_schema
        assert result_schema.get("type") == "array", result_schema

        prev_planfi_bin = os.environ.get("PLANFI_BIN")
        try:
            os.environ["PLANFI_BIN"] = str(binary)
            env_client = PlanFiClient(db=db)
            assert env_client.binary == str(binary)
            assert env_client.version() == ver
            override_client = PlanFiClient(binary="explicit-override", db=db)
            assert override_client.binary == "explicit-override"
        finally:
            if prev_planfi_bin is None:
                os.environ.pop("PLANFI_BIN", None)
            else:
                os.environ["PLANFI_BIN"] = prev_planfi_bin

        catalog = client.catalog(domain="forecast")
        names = {op["name"] for op in catalog}
        assert {"forecast", "backtest", "calculate", "replay-forecast"}.issubset(names), names

        # 1b. Catalog access & exclude_deprecated filters + positional backward compatibility (AC-3, AC-4).
        access_landmarks: list[tuple[OperationAccess, str]] = [
            ("read", "budget-month"),
            ("none", "forecast"),
            ("write", "save-entry"),
            ("action-dependent", "use-budget-cash"),
        ]
        for mode, landmark in access_landmarks:
            filtered = client.catalog(access=mode)
            assert len(filtered) > 0, mode
            assert all(op["householdAccess"] == mode for op in filtered), (mode, filtered)
            assert any(op["name"] == landmark for op in filtered), (mode, landmark)

        canonical_ops = client.catalog(exclude_deprecated=True)
        assert len(canonical_ops) > 0
        assert all("deprecatedFor" not in op for op in canonical_ops)
        canonical_names = {op["name"] for op in canonical_ops}
        assert {"list-budget-records", "list-bank-transfers"}.issubset(canonical_names), canonical_names
        assert "budget-records" not in canonical_names
        assert "bank-transfers" not in canonical_names

        bank_read_canonical = client.catalog(domain="bank", access="read", exclude_deprecated=True)
        assert len(bank_read_canonical) > 0
        assert all(
            op["domain"] == "bank" and op["householdAccess"] == "read" and "deprecatedFor" not in op
            for op in bank_read_canonical
        )
        bank_read_names = {op["name"] for op in bank_read_canonical}
        assert "list-bank-transfers" in bank_read_names
        assert "bank-transfers" not in bank_read_names

        assert client.catalog(domain="quotes", access="none") == []

        positional_ops = client.catalog("forecast", "forecast")
        assert any(op["name"] == "forecast" for op in positional_ops), positional_ops

        unfiltered = client.catalog()
        assert client.catalog(access="") == unfiltered
        assert client.catalog(exclude_deprecated=False) == unfiltered

        for bad_access in ("bogus", "READ", " read"):
            try:
                client.catalog(access=bad_access)
                raise AssertionError(f"expected PlanFiError for access={bad_access!r}")
            except PlanFiError as err:
                assert err.code == "invalid_input", (bad_access, err.code)
        assert not db.exists(), "catalog discovery must not create household database"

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
        assert state1["digest"] != state0["digest"] and state1["scenarioRevisions"]["sample"] == "2"

        # 3. Structured error + RFC 6901 pointer + JSON syntax source/line/column + leading-dash guard.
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

        bad_json = Path(work) / "bad-forecast.json"
        bad_json.write_text('{\n  "months": }\n', encoding="utf-8")
        try:
            client.run_raw(["ops", "forecast", str(bad_json)])
            raise AssertionError("expected PlanFiError for JSON syntax error")
        except PlanFiError as err:
            assert err.code == "invalid_input", err.code
            assert err.source == str(bad_json), err.source
            assert err.line == 2, err.line
            assert isinstance(err.column, int) and err.column >= 1, err.column

        # 3b. Multi-currency helpers: currency_amount(), unit_price(), CurrencyValue + is_known() TypeGuard.
        assert currency_amount("EUR", "20.00") == {"currency": "EUR", "amount": "20.00"}
        assert unit_price("123.4567") == {"currency": "USD", "amount": "123.4567"}

        fx_db = Path(work) / "fx-test.sqlite"
        fx_client = PlanFiClient(binary=binary, db=fx_db)
        fx_client.call("set-reporting-currency", {"currency": "GBP"})
        fx_client.call("save-currency-budget-records", {
            "accounts": [
                {"id": "wallet", "date": "2026-01-01", "opening": currency_amount("GBP", "12.50")},
                {"id": "savings", "date": "2026-01-01", "opening": currency_amount("EUR", "20.00")},
            ]
        })
        missing_fx = fx_client.call("household-currency-report", {"asOf": "2026-01-31"})
        net_worth_missing: CurrencyValue = missing_fx["netWorth"]
        assert not is_known(net_worth_missing)
        assert unwrap_observation(net_worth_missing) is None
        assert net_worth_missing["reason"]

        fx_client.call("save-exchange-rates", {
            "rates": [{
                "baseCurrency": "EUR",
                "quoteCurrency": "GBP",
                "date": "2026-01-31",
                "rate": "0.80",
                "source": "Synthetic statement",
            }]
        })
        resolved_fx = fx_client.call("household-currency-report", {"asOf": "2026-01-31"})
        net_worth_resolved: CurrencyValue = resolved_fx["netWorth"]
        assert is_known(net_worth_resolved)
        assert net_worth_resolved["value"] == {"currency": "GBP", "amount": "28.50"}
        assert unwrap_observation(net_worth_resolved) == {"currency": "GBP", "amount": "28.50"}

        # 3c. Per-call timeout override with no orphan processes.
        slow_bin = Path(work) / "slow-planfi.py"
        pid_file = Path(work) / "slow.pid"
        slow_bin.write_text(
            f"#!{sys.executable}\n"
            "import os, pathlib, time\n"
            f"pathlib.Path({str(pid_file)!r}).write_text(str(os.getpid()), encoding='utf-8')\n"
            "time.sleep(30)\n",
            encoding="utf-8",
        )
        slow_bin.chmod(0o755)
        slow_client = PlanFiClient(binary=slow_bin, timeout=30.0)
        start = time.monotonic()
        try:
            slow_client.run_raw(["ops", "catalog"], timeout=0.35)
            raise AssertionError("expected PlanFiError on timeout")
        except PlanFiError as err:
            assert err.code == "timeout", err.code
        assert time.monotonic() - start < 3.0, "timeout should fail promptly"
        assert pid_file.exists(), "slow helper should have recorded its PID"
        child_pid = int(pid_file.read_text(encoding="utf-8").strip())
        time.sleep(0.05)
        try:
            os.kill(child_pid, 0)
            raise AssertionError(f"timed-out child process {child_pid} is still alive")
        except ProcessLookupError:
            pass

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
