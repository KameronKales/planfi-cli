"""End-to-end integration test for sdk/python/planfi_client.py against a built planfi binary."""
import ast
import json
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
            ("action-dependent", "ingest-normalized-batch"),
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

        # 4b. Generate bundled Python TypedDict declarations via `-all`, `-domain quotes`, `-domain ownership`, `-domain documents`, and `-domain governance`.
        full_catalog = {op["name"] for op in client.catalog()}
        quotes_catalog = {op["name"] for op in client.catalog(domain="quotes")}
        ownership_catalog = {op["name"] for op in client.catalog(domain="ownership")}
        documents_catalog = {op["name"] for op in client.catalog(domain="documents")}
        governance_catalog = {op["name"] for op in client.catalog(domain="governance")}
        assert len(ownership_catalog) == 13, ownership_catalog
        assert len(documents_catalog) == 10, documents_catalog
        assert len(governance_catalog) == 20, governance_catalog
        for label, extra_args, expected_names in [
            ("all.py", ["-all"], full_catalog),
            ("quotes.py", ["-domain", "quotes"], quotes_catalog),
            ("ownership.py", ["-domain", "ownership"], ownership_catalog),
            ("documents.py", ["-domain", "documents"], documents_catalog),
            ("governance.py", ["-domain", "governance"], governance_catalog),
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
            if label == "ownership.py":
                assert {"SaveOwnershipEdgeRequest", "AuditOwnershipResult"}.issubset(ns), label
            elif label == "documents.py":
                assert {
                    "SaveDocumentRefRequest",
                    "SaveAdvisorContactRequest",
                    "CheckDocumentsResult",
                    "AuditLogResult",
                }.issubset(ns), label
            elif label == "governance.py":
                assert {
                    "StageChangeProposalRequest",
                    "StageChangeProposalResult",
                    "CommitChangeProposalResult",
                    "SaveDecisionRecordRequest",
                    "SaveExceptionStateRequest",
                    "VerifyDecisionExecutionResult",
                }.issubset(ns), label
            else:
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

        # 5. Ownership CRUD, audit, and error-envelope parity on synthetic household fixture.
        own_db = Path(work) / "ownership-test.sqlite"
        own_client = PlanFiClient(binary=binary, db=own_db)
        own_client.call("save-real-estate-property", {
            "property": {
                "id": "home",
                "name": "Elm Street Home",
                "kind": "primary_residence",
                "owner": "Alex & Ren",
                "purchaseDate": "2020-05-01",
                "purchasePrice": usd("550000.00"),
                "primaryResidenceStartDate": "2020-05-01",
                "primaryResidenceEndDate": "2026-06-01",
            }
        })
        for ent in [
            {"id": "alex", "kind": "person", "displayName": "Alex Rivera"},
            {"id": "ren", "kind": "person", "displayName": "Ren Rivera"},
            {"id": "jo", "kind": "person", "displayName": "Jo Rivera"},
            {"id": "elm", "kind": "trust", "displayName": "Elm Family Revocable Trust"},
        ]:
            saved_ent = own_client.call("save-household-entity", {"effectiveAt": "2026-06-01", "payload": ent})
            assert saved_ent["revision"] == "1" and saved_ent["status"] == "active", saved_ent

        listed_ents = own_client.call("list-household-entities", {})
        assert [e["payload"]["id"] for e in listed_ents] == ["alex", "elm", "jo", "ren"]
        got_alex = own_client.call("get-household-entity", {"id": "alex"})
        assert got_alex["payload"]["displayName"] == "Alex Rivera"

        inst = own_client.call("save-estate-instrument", {
            "effectiveAt": "2026-06-01",
            "payload": {
                "id": "elm-trust",
                "kind": "revocable_trust",
                "subjectRefs": ["entity:elm"],
                "appointments": [
                    {"role": "grantor", "entityRef": "entity:alex", "priority": 1},
                    {"role": "grantor", "entityRef": "entity:ren", "priority": 1},
                    {"role": "trustee", "entityRef": "entity:alex", "priority": 1},
                    {"role": "trustee", "entityRef": "entity:ren", "priority": 1},
                    {"role": "successor_trustee", "entityRef": "entity:jo", "priority": 2},
                ],
            },
        })
        assert inst["revision"] == "1"
        assert own_client.call("get-estate-instrument", {"id": "elm-trust"})["payload"]["id"] == "elm-trust"
        assert len(own_client.call("list-estate-instruments", {})) == 1

        edge1 = own_client.call("save-ownership-edge", {
            "effectiveAt": "2026-06-01",
            "payload": {
                "assetRef": "property:home",
                "currentTitling": {"kind": "joint", "holderRefs": ["entity:alex", "entity:ren"]},
                "targetTitling": {"kind": "trust", "holderRefs": ["entity:elm"]},
                "fundingStatus": "pending",
                "owners": [{"entityRef": "entity:alex", "bps": 5000}, {"entityRef": "entity:ren", "bps": 5000}],
                "beneficiaries": {"applicability": "not_applicable"},
                "transferEvidence": "survivorship",
                "verifiedAsOf": "2026-06-01",
            },
        })
        assert edge1["revision"] == "1"
        assert own_client.call("get-ownership-edge", {"assetRef": "property:home"})["revision"] == "1"
        assert len(own_client.call("list-ownership-edges", {})) == 1

        audit1 = own_client.call("audit-ownership", {})
        assert audit1 == {
            "complete": True,
            "assetsReviewed": 1,
            "findings": [{"ref": "property:home", "code": "pending_trust_retitling", "path": "/currentTitling"}],
        }, audit1

        edge2 = own_client.call("save-ownership-edge", {
            "effectiveAt": "2026-06-02",
            "expectedRevision": "1",
            "payload": {
                "assetRef": "property:home",
                "currentTitling": {"kind": "trust", "holderRefs": ["entity:elm"]},
                "targetTitling": {"kind": "trust", "holderRefs": ["entity:elm"]},
                "fundingStatus": "funded",
                "owners": [{"entityRef": "entity:elm", "bps": 10000}],
                "beneficiaries": {"applicability": "not_applicable"},
                "transferEvidence": "none",
                "verifiedAsOf": "2026-06-02",
            },
        })
        assert edge2["revision"] == "2"
        audit2 = own_client.call("audit-ownership", {})
        assert audit2 == {"complete": True, "assetsReviewed": 1, "findings": []}, audit2

        # Error paths: already_exists, not_found, revision_conflict, invalid_input with JSON Pointer.
        try:
            own_client.call("save-household-entity", {
                "effectiveAt": "2026-06-02",
                "payload": {"id": "alex", "kind": "person", "displayName": "Dup"},
            })
            raise AssertionError("expected already_exists")
        except PlanFiError as err:
            assert err.code == "already_exists", err.code

        try:
            own_client.call("get-ownership-edge", {"assetRef": "policy:missing"})
            raise AssertionError("expected not_found")
        except PlanFiError as err:
            assert err.code == "not_found", err.code

        try:
            own_client.call("archive-ownership-edge", {
                "assetRef": "property:home",
                "effectiveAt": "2026-06-03",
                "expectedRevision": "1",
            })
            raise AssertionError("expected revision_conflict")
        except PlanFiError as err:
            assert err.code == "revision_conflict", err.code

        try:
            own_client.call("save-ownership-edge", {
                "effectiveAt": "2026-06-02",
                "payload": {
                    "assetRef": "policy:bad-bps",
                    "currentTitling": {"kind": "individual", "holderRefs": ["entity:alex"]},
                    "targetTitling": {"kind": "individual", "holderRefs": ["entity:alex"]},
                    "fundingStatus": "intentionally_outside",
                    "owners": [{"entityRef": "entity:alex", "bps": 9999}],
                },
            })
            raise AssertionError("expected invalid_input")
        except PlanFiError as err:
            assert err.code == "invalid_input" and err.pointer == "/payload/owners", (err.code, err.pointer)

        archived_edge = own_client.call("archive-ownership-edge", {
            "assetRef": "property:home",
            "effectiveAt": "2026-06-03",
            "expectedRevision": "2",
        })
        assert archived_edge["status"] == "tombstoned" and archived_edge["revision"] == "3"
        archived_inst = own_client.call("archive-estate-instrument", {
            "id": "elm-trust",
            "effectiveAt": "2026-06-03",
            "expectedRevision": "1",
        })
        assert archived_inst["status"] == "tombstoned" and archived_inst["revision"] == "2"
        archived_ent = own_client.call("archive-household-entity", {
            "id": "jo",
            "effectiveAt": "2026-06-03",
            "expectedRevision": "1",
        })
        assert archived_ent["status"] == "tombstoned" and archived_ent["revision"] == "2"

        # 6. Documents, advisors, freshness check, and audit-log parity on synthetic household fixture.
        doc_db = Path(work) / "documents-test.sqlite"
        doc_client = PlanFiClient(binary=binary, db=doc_db)
        doc_client.call("save-real-estate-property", {
            "property": {
                "id": "home",
                "name": "Elm Street Home",
                "kind": "primary_residence",
                "owner": "Alex & Ren",
                "purchaseDate": "2020-05-01",
                "purchasePrice": usd("550000.00"),
                "primaryResidenceStartDate": "2020-05-01",
                "primaryResidenceEndDate": "2026-06-01",
            }
        })
        for ent in [
            {"id": "alex", "kind": "person", "displayName": "Alex Rivera"},
            {"id": "ren", "kind": "person", "displayName": "Ren Rivera"},
        ]:
            doc_client.call("save-household-entity", {"effectiveAt": "2026-06-01", "payload": ent})

        sha1 = "1" * 64
        sha2 = "2" * 64
        sha3 = "3" * 64
        saved_policy = doc_client.call("save-document-ref", {
            "effectiveAt": "2026-06-01",
            "actorEntityId": "alex",
            "payload": {
                "id": "policy-home-2026",
                "kind": "policy_dec",
                "title": "Homeowners Policy Declarations",
                "uri": "file:///demo/home-policy-2026.pdf",
                "sha256": sha1,
                "effectiveDate": "2026-06-01",
                "expiresOn": "2026-06-30",
                "verifiedAt": "2026-06-01T12:00:00Z",
                "linkedRefs": ["policy:home"],
            },
        })
        assert saved_policy["revision"] == "1" and saved_policy["status"] == "active"
        saved_deed = doc_client.call("save-document-ref", {
            "effectiveAt": "2026-06-01",
            "actorEntityId": "alex",
            "payload": {
                "id": "home-deed-2026",
                "kind": "deed",
                "title": "Elm Street Home Recorded Deed",
                "uri": "file:///demo/home-deed.pdf",
                "sha256": sha2,
                "effectiveDate": "2026-06-01",
                "linkedRefs": ["property:home"],
            },
        })
        assert saved_deed["revision"] == "1"
        assert doc_client.call("get-document-ref", {"id": "home-deed-2026"})["payload"]["id"] == "home-deed-2026"
        assert [d["payload"]["id"] for d in doc_client.call("list-document-refs", {"linkedRef": "property:home"})] == [
            "home-deed-2026"
        ]

        saved_adv = doc_client.call("save-advisor-contact", {
            "effectiveAt": "2026-06-01",
            "actorEntityId": "alex",
            "sourceDocId": "home-deed-2026",
            "payload": {
                "id": "cpa-pat",
                "role": "cpa",
                "name": "Pat Chen",
                "firm": "Example Tax Advisory",
                "email": "pat@example.invalid",
                "phone": "555-0100",
                "linkedRefs": ["property:home", "doc:home-deed-2026"],
            },
        })
        assert saved_adv["revision"] == "1" and saved_adv["payload"]["linkedRefs"] == [
            "doc:home-deed-2026",
            "property:home",
        ]
        assert doc_client.call("get-advisor-contact", {"id": "cpa-pat"})["payload"]["name"] == "Pat Chen"
        assert len(doc_client.call("list-advisor-contacts", {"role": "cpa", "linkedRef": "doc:home-deed-2026"})) == 1

        check_june30 = doc_client.call("check-documents", {
            "asOf": "2026-06-30",
            "requirements": [
                {"kind": "policy_dec", "linkedRef": "policy:home"},
                {"kind": "deed", "linkedRef": "property:home"},
                {"kind": "1040", "linkedRef": "entity:ren", "taxYear": 2025},
                {"kind": "deed", "linkedRef": "property:missing"},
            ],
        })
        assert check_june30["complete"] is False
        assert [row["status"] for row in check_june30["checks"]] == [
            "current",
            "unverified",
            "missing",
            "unknown_target",
        ], check_june30
        check_june30_json = json.dumps(check_june30)
        assert "file:///" not in check_june30_json and "pat@example.invalid" not in check_june30_json

        check_july1 = doc_client.call("check-documents", {
            "asOf": "2026-07-01",
            "requirements": [{"kind": "policy_dec", "linkedRef": "policy:home"}],
        })
        assert check_july1["complete"] is False and check_july1["checks"][0]["status"] == "expired"

        doc_client.call("save-document-ref", {
            "effectiveAt": "2026-07-01",
            "expectedRevision": "1",
            "actorEntityId": "alex",
            "payload": {
                "id": "policy-home-2026",
                "kind": "policy_dec",
                "title": "Homeowners Policy Declarations Renewed",
                "uri": "file:///demo/home-policy-2027.pdf",
                "sha256": sha3,
                "effectiveDate": "2026-07-01",
                "expiresOn": "2027-06-30",
                "verifiedAt": "2026-07-01T09:00:00Z",
                "linkedRefs": ["policy:home"],
            },
        })
        check_renewed = doc_client.call("check-documents", {
            "asOf": "2026-07-01",
            "requirements": [{"kind": "policy_dec", "linkedRef": "policy:home"}],
        })
        assert check_renewed["complete"] is True and check_renewed["checks"][0]["status"] == "current"

        # Audit log filter & limit-1 cursor pagination.
        src_audit = doc_client.call("audit-log", {"sourceDocId": "home-deed-2026"})
        assert len(src_audit["entries"]) == 1
        assert src_audit["entries"][0]["targetRef"] == {"domain": "advisor-contact", "keyParts": ["cpa-pat"]}
        assert len(src_audit["coveredDomains"]) == 31
        assert "close-policy" in src_audit["coveredDomains"]
        assert "standing-authorization" in src_audit["coveredDomains"]
        assert "standing-authorization-usage" in src_audit["coveredDomains"]
        audit_json = json.dumps(src_audit)
        assert "file:///" not in audit_json and "pat@example.invalid" not in audit_json

        paged_entries = []
        cursor = None
        while True:
            req_body = {"actorEntityId": "alex", "limit": 1}
            if cursor:
                req_body["after"] = cursor
            page = doc_client.call("audit-log", req_body)
            paged_entries.extend(page["entries"])
            cursor = page.get("nextCursor")
            if not cursor:
                break
        assert len(paged_entries) == 4, paged_entries

        # Structured error paths: already_exists, not_found, revision_conflict, invalid_input + JSON Pointer.
        try:
            doc_client.call("save-advisor-contact", {
                "effectiveAt": "2026-07-01",
                "payload": {"id": "cpa-pat", "role": "cpa", "name": "Dup", "linkedRefs": []},
            })
            raise AssertionError("expected already_exists")
        except PlanFiError as err:
            assert err.code == "already_exists", err.code

        try:
            doc_client.call("get-document-ref", {"id": "missing"})
            raise AssertionError("expected not_found")
        except PlanFiError as err:
            assert err.code == "not_found", err.code

        try:
            doc_client.call("archive-document-ref", {
                "id": "policy-home-2026",
                "effectiveAt": "2026-07-02",
                "expectedRevision": "1",
            })
            raise AssertionError("expected revision_conflict")
        except PlanFiError as err:
            assert err.code == "revision_conflict", err.code

        try:
            doc_client.call("save-document-ref", {
                "effectiveAt": "2026-07-01",
                "payload": {
                    "id": "bad-uri",
                    "kind": "deed",
                    "title": "Bad",
                    "uri": "https://example.invalid/bad.pdf",
                    "sha256": sha1,
                    "effectiveDate": "2026-07-01",
                    "linkedRefs": [],
                },
            })
            raise AssertionError("expected invalid_input")
        except PlanFiError as err:
            assert err.code == "invalid_input" and err.pointer == "/payload/uri", (err.code, err.pointer)

        arch_adv = doc_client.call("archive-advisor-contact", {
            "id": "cpa-pat",
            "effectiveAt": "2026-07-02",
            "expectedRevision": "1",
        })
        assert arch_adv["status"] == "tombstoned" and arch_adv["revision"] == "2"
        arch_doc = doc_client.call("archive-document-ref", {
            "id": "home-deed-2026",
            "effectiveAt": "2026-07-02",
            "expectedRevision": "1",
        })
        assert arch_doc["status"] == "tombstoned" and arch_doc["revision"] == "2"

        # C3: OtherAsset, per-house utilities/payment plumbing, list-cards, property-summary (Cases F-1..F-6).
        c3_db = str(Path(work) / "c3-sdk.sqlite")
        c3 = PlanFiClient(binary, db=c3_db)

        # Verify all 6 new C3 ops appear in catalog.
        all_names = {op["name"] for op in c3.catalog()}
        for op_name in (
            "save-other-asset",
            "get-other-asset",
            "list-other-assets",
            "archive-other-asset",
            "list-cards",
            "property-summary",
        ):
            assert op_name in all_names, f"missing C3 op {op_name}"

        # F-1: Opening cash $10,000.00 -> llc-1 ($25,000.07) + boat-1 ($0.00) -> unvalued note-1.
        c3.call("set-opening-cash", {"date": "2026-01-01", "amount": usd("10000.00")})
        f1_ctrl = c3.call("household-currency-report", {"asOf": "2026-06-30"})
        assert f1_ctrl["netWorth"] == {"status": "known", "value": {"currency": "USD", "amount": "10000.00"}}

        c3.call("save-other-asset", {
            "effectiveAt": "2026-03-01",
            "payload": {
                "id": "llc-1",
                "kind": "private_business",
                "name": "Family Holdings LLC",
                "valuationUsd": usd("25000.07"),
                "valuedAsOf": "2026-03-01",
                "costBasisUsd": usd("10000.00"),
            },
        })
        c3.call("save-other-asset", {
            "effectiveAt": "2026-04-01",
            "payload": {
                "id": "boat-1",
                "kind": "boat",
                "name": "Lake Skiff",
                "valuationUsd": usd("0.00"),
                "valuedAsOf": "2026-04-01",
            },
        })
        got_llc = c3.call("get-other-asset", {"id": "llc-1"})
        assert got_llc["revision"] == "1" and got_llc["payload"]["valuationUsd"] == usd("25000.07")
        f1_known = c3.call("household-currency-report", {"asOf": "2026-06-30"})
        assert f1_known["netWorth"]["status"] == "known" and f1_known["netWorth"]["value"]["amount"] == "35000.07"
        f1_before = c3.call("household-currency-report", {"asOf": "2026-02-28"})
        assert f1_before["netWorth"]["value"]["amount"] == "10000.00"

        c3.call("save-other-asset", {
            "effectiveAt": "2026-05-01",
            "payload": {"id": "note-1", "kind": "note", "name": "Family Note"},
        })
        f1_unvalued = c3.call("household-currency-report", {"asOf": "2026-06-30"})
        assert f1_unvalued["knownNetWorth"]["amount"] == "35000.07"
        assert f1_unvalued["missingAccountCount"] == 1
        assert f1_unvalued["netWorth"] == {"status": "unknown", "reason": "incomplete-inputs"}

        # F-2: Secret / BIP-39 rejection boundary fails closed with zero echo.
        try:
            c3.call("save-other-asset", {
                "effectiveAt": "2026-06-01",
                "payload": {
                    "id": "bad-crypto",
                    "kind": "crypto_custody",
                    "name": "Bad Vault",
                    "custodyNote": "abandon ability able about above absent absorb abstract absurd abuse access accident",
                },
            })
            raise AssertionError("expected invalid_input for BIP-39")
        except PlanFiError as err:
            assert err.code == "invalid_input" and err.pointer == "/payload/custodyNote"
            assert "abandon" not in err.message

        # F-6: Native OtherAsset in C1 audit-ownership lifecycle.
        c3.call("save-household-entity", {
            "effectiveAt": "2024-06-01",
            "payload": {"id": "alex", "kind": "person", "displayName": "Alex Rivera"},
        })
        c3.call("save-household-entity", {
            "effectiveAt": "2024-06-01",
            "payload": {"id": "ren", "kind": "person", "displayName": "Ren Rivera"},
        })
        audit1 = c3.call("audit-ownership", {})
        assert any(f["code"] == "missing_ownership_edge" and f["ref"] == "other:llc-1" for f in audit1["findings"])
        c3.call("save-ownership-edge", {
            "effectiveAt": "2026-06-01",
            "payload": {
                "assetRef": "other:llc-1",
                "currentTitling": {"kind": "individual", "holderRefs": ["entity:alex"]},
                "targetTitling": {"kind": "individual", "holderRefs": ["entity:alex"]},
                "fundingStatus": "intentionally_outside",
                "owners": [{"entityRef": "entity:alex", "bps": 10000}],
                "beneficiaries": {"applicability": "not_applicable"},
                "transferEvidence": "pod_tod",
                "verifiedAsOf": "2026-06-01",
            },
        })
        audit2 = c3.call("audit-ownership", {})
        assert not any(f["ref"] == "other:llc-1" and f["code"] == "missing_ownership_edge" for f in audit2["findings"])
        arch_llc = c3.call("archive-other-asset", {
            "id": "llc-1",
            "effectiveAt": "2026-06-15",
            "expectedRevision": "1",
        })
        assert arch_llc["status"] == "tombstoned" and arch_llc["revision"] == "2"
        audit3 = c3.call("audit-ownership", {})
        assert any(f["code"] == "unresolved_asset" and f["ref"] == "other:llc-1" for f in audit3["findings"])

        # F-3 / F-4 / F-5: PropertySummary rollup, PMI boundary, §121 basis, list-cards, multi-property isolation, zero URI leak.
        c3.call("save-lender-loan", {
            "id": "mtg-1",
            "date": "2024-06-01",
            "principal": usd("400000.00"),
            "openingEscrow": usd("2400.00"),
            "originalTermMonths": 360,
            "monthlyPI": usd("2398.20"),
            "pmi": {"monthly": usd("125.00"), "months": 24},
            "autopayAccountId": "joint-checking",
        })
        c3.call("save-real-estate-property", {
            "property": {
                "id": "main-home",
                "name": "Main Street Home",
                "kind": "primary_residence",
                "owner": "Alex & Ren",
                "purchaseDate": "2024-06-01",
                "purchasePrice": usd("500000.00"),
                "closingCosts": usd("12500.00"),
                "capitalImprovements": usd("15000.00"),
                "costBasisAdjustmentUsd": usd("3250.50"),
                "primaryResidenceStartDate": "2024-06-01",
                "primaryResidenceEndDate": "2026-06-15",
                "lenderLoanId": "mtg-1",
            },
        })
        loans_list = c3.call("list-lender-loans", {})
        c3.call("save-lender-loan", {
            "id": "mtg-1",
            "date": "2024-06-01",
            "principal": usd("400000.00"),
            "openingEscrow": usd("2400.00"),
            "originalTermMonths": 360,
            "monthlyPI": usd("2398.20"),
            "pmi": {"monthly": usd("125.00"), "months": 24},
            "propertyId": "main-home",
            "autopayAccountId": "joint-checking",
            "revision": loans_list[0]["revision"],
        })
        posting = c3.call("save-manual-posting", {
            "id": "mtg-pay-may",
            "destination": "joint-checking",
            "date": "2026-05-01",
            "payee": "First Mortgage Servicer",
            "amount": usd("-2998.20"),
        })
        c3.call("record-loan-payment", {
            "loanId": "mtg-1",
            "destination": "joint-checking",
            "fitId": posting["fitId"],
            "revision": posting["revision"],
            "principal": usd("500.00"),
            "interest": usd("1898.20"),
            "escrow": usd("600.00"),
        })
        c3.call("save-card", {
            "id": "everyday",
            "name": "Everyday Rewards",
            "closingDay": 25,
            "paymentDay": 18,
            "autopayAccountId": "joint-checking",
            "primaryHolderEntityRef": "entity:alex",
            "authorizedUserEntityRefs": ["entity:ren"],
        })
        c3.call("save-card", {
            "id": "cabin-card",
            "name": "Cabin Card",
            "closingDay": 20,
            "paymentDay": 15,
        })
        cards = c3.call("list-cards", {})
        assert [cd["id"] for cd in cards] == ["cabin-card", "everyday"]
        assert cards[1]["autopayAccountId"] == "joint-checking"

        for bill in (
            {"id": "electric", "name": "City Electric", "kind": "expense", "category": "utilities", "cardId": "everyday", "frequency": "monthly", "startDate": "2026-01-01", "amount": usd("149.99"), "obligationMeta": {"linkedPropertyId": "main-home", "provider": "City Power", "accountNumberLast4": "4821", "autopay": True, "paymentMethodRef": "card:everyday", "portalUrl": "https://power.example.invalid/pay"}},
            {"id": "water", "name": "City Water", "kind": "expense", "category": "utilities", "frequency": "quarterly", "startDate": "2026-01-01", "amount": usd("100.01"), "obligationMeta": {"linkedPropertyId": "main-home", "autopay": True, "paymentMethodRef": "account:joint-checking"}},
            {"id": "lawn", "name": "Lawn Service", "kind": "expense", "category": "maintenance", "frequency": "weekly", "startDate": "2026-01-01", "amount": usd("45.00"), "obligationMeta": {"linkedPropertyId": "main-home", "autopay": True, "paymentMethodRef": "account:joint-checking"}},
            {"id": "hoa", "name": "HOA Dues", "kind": "expense", "category": "hoa", "frequency": "annual", "startDate": "2026-01-01", "amount": usd("600.00"), "obligationMeta": {"linkedPropertyId": "main-home", "autopay": True, "paymentMethodRef": "account:joint-checking"}},
            {"id": "ended-gas", "name": "Old Gas", "kind": "expense", "category": "utilities", "frequency": "monthly", "startDate": "2025-01-01", "endDate": "2025-12-31", "amount": usd("80.00"), "obligationMeta": {"linkedPropertyId": "main-home", "autopay": True, "paymentMethodRef": "account:joint-checking"}},
        ):
            c3.call("save-entry", {"entry": bill})

        c3.call("save-document-ref", {
            "effectiveAt": "2026-05-01",
            "payload": {
                "id": "main-deed",
                "kind": "deed",
                "title": "Main Home Deed",
                "uri": "file:///demo/main-deed.pdf",
                "sha256": sha1,
                "effectiveDate": "2024-06-01",
                "verifiedAt": "2026-05-01T12:00:00Z",
                "linkedRefs": ["property:main-home"],
            },
        })
        c3.call("save-document-ref", {
            "effectiveAt": "2026-05-01",
            "payload": {
                "id": "main-roof",
                "kind": "capital_improvement",
                "title": "Roof Invoice",
                "uri": "file:///demo/main-roof.pdf",
                "sha256": sha2,
                "effectiveDate": "2025-07-01",
                "verifiedAt": "2026-05-01T12:00:00Z",
                "linkedRefs": ["property:main-home"],
            },
        })
        c3.call("save-ownership-edge", {
            "effectiveAt": "2026-05-01",
            "payload": {
                "assetRef": "property:main-home",
                "currentTitling": {"kind": "joint", "holderRefs": ["entity:alex", "entity:ren"]},
                "targetTitling": {"kind": "joint", "holderRefs": ["entity:alex", "entity:ren"]},
                "fundingStatus": "intentionally_outside",
                "owners": [{"entityRef": "entity:alex", "bps": 5000}, {"entityRef": "entity:ren", "bps": 5000}],
                "beneficiaries": {"applicability": "not_applicable"},
                "transferEvidence": "survivorship",
                "verifiedAsOf": "2026-05-01",
            },
        })
        c3.call("save-real-estate-property", {
            "property": {
                "id": "cabin",
                "name": "Pine Lake Cabin",
                "kind": "primary_residence",
                "owner": "Alex & Ren",
                "purchaseDate": "2023-06-01",
                "purchasePrice": usd("200000.00"),
                "primaryResidenceStartDate": "2023-06-01",
                "primaryResidenceEndDate": "2026-06-15",
            },
        })
        c3.call("save-entry", {
            "entry": {
                "id": "cabin-power",
                "name": "Cabin Power",
                "kind": "expense",
                "category": "utilities",
                "cardId": "cabin-card",
                "frequency": "monthly",
                "startDate": "2026-01-01",
                "amount": usd("75.00"),
                "obligationMeta": {"linkedPropertyId": "cabin", "paymentMethodRef": "card:cabin-card"},
            },
        })

        may_sum = c3.call("property-summary", {"asOf": "2026-05-15", "propertyId": "main-home"})
        assert may_sum["properties"][0]["mortgages"][0]["activeMonthlyPMIUsd"] == usd("125.00")

        june_sum = c3.call("property-summary", {"asOf": "2026-06-15"})
        june_json = json.dumps(june_sum)
        assert "file:///" not in june_json and '"uri"' not in june_json
        assert [p["property"]["id"] for p in june_sum["properties"]] == ["cabin", "main-home"]
        cabin_item, main_item = june_sum["properties"]
        assert main_item["mortgages"][0]["remainingDebtUsd"] == usd("399500.00")
        assert main_item["mortgages"][0]["escrowBalanceUsd"] == usd("3000.00")
        assert main_item["mortgages"][0]["activeMonthlyPMIUsd"] == usd("0.00")
        assert main_item["costBasis"]["adjustedBasisUsd"] == usd("530750.50")
        assert main_item["costBasis"]["basisAuditStatus"] == "documented"
        assert main_item["recurringCostSummary"]["activeBillCount"] == 4
        assert main_item["recurringCostSummary"]["annualizedRecurringBillsUsd"] == usd("5139.92")
        assert main_item["recurringCostSummary"]["monthlyEquivalentRecurringBillsUsd"] == usd("428.33")
        assert main_item["completeness"] == {"complete": True, "gaps": []}
        assert cabin_item["completeness"]["complete"] is False
        assert [g["code"] for g in cabin_item["completeness"]["gaps"]] == [
            "missing_card_autopay",
            "missing_deed",
            "missing_ownership_edge",
            "unconfigured_bill_autopay",
        ]

        # C4 Risk domain end-to-end integration (5 ops: save/get/list/archive-insurance-policy + assess-household-risk).
        risk_db = Path(work) / "c4_risk.sqlite"
        c4 = PlanFiClient(binary=binary, db=str(risk_db))
        risk_catalog = c4.catalog(domain="risk")
        assert [op["name"] for op in risk_catalog] == [
            "archive-insurance-policy",
            "assess-household-risk",
            "get-insurance-policy",
            "list-insurance-policies",
            "save-insurance-policy",
        ]
        c4.call("save-household-entity", {
            "effectiveAt": "2026-01-01",
            "payload": {"id": "alex", "kind": "person", "displayName": "Alex Rivera"},
        })
        c4.call("save-household-entity", {
            "effectiveAt": "2026-01-01",
            "payload": {"id": "sam", "kind": "person", "displayName": "Sam Rivera"},
        })
        saved_term = c4.call("save-insurance-policy", {
            "effectiveAt": "2026-01-01",
            "payload": {
                "id": "term-port",
                "kind": "term_life",
                "carrier": "Example Mutual Life",
                "policyNumber": "TL-2026-01",
                "employerSponsored": False,
                "insuredEntityId": "alex",
                "ownerEntityId": "alex",
                "coverageAmount": usd("1000000.00"),
                "deductible": usd("0.00"),
                "annualPremium": usd("960.00"),
                "renewalDate": "2026-01-01",
                "termEndDate": "2028-06-15",
                "beneficiaries": {"primary": [{"entityId": "sam", "bps": 10000}]},
            },
        })
        assert saved_term["status"] == "active" and saved_term["revision"] == "1"
        assert saved_term["payload"]["employerSponsored"] is False
        got_term = c4.call("get-insurance-policy", {"id": "term-port"})
        assert got_term["payload"]["coverageAmount"] == usd("1000000.00")

        c4.call("save-insurance-policy", {
            "effectiveAt": "2026-01-01",
            "payload": {
                "id": "term-emp",
                "kind": "term_life",
                "carrier": "Example Group Life",
                "policyNumber": "GRP-2026-02",
                "employerSponsored": True,
                "insuredEntityId": "alex",
                "ownerEntityId": "alex",
                "coverageAmount": usd("800000.00"),
                "deductible": usd("0.00"),
                "annualPremium": usd("0.00"),
                "renewalDate": "2026-01-01",
                "termEndDate": "2035-12-31",
            },
        })
        c4.call("save-insurance-policy", {
            "effectiveAt": "2026-01-01",
            "payload": {
                "id": "umb-1",
                "kind": "umbrella",
                "carrier": "Example Excess",
                "policyNumber": "UMB-2026-01",
                "employerSponsored": False,
                "insuredEntityId": "alex",
                "ownerEntityId": "alex",
                "coverageAmount": usd("1000000.00"),
                "deductible": usd("0.00"),
                "annualPremium": usd("425.00"),
                "renewalDate": "2026-01-01",
            },
        })
        emp_policies = c4.call("list-insurance-policies", {"employerSponsored": True})
        assert [p["payload"]["id"] for p in emp_policies] == ["term-emp"]

        risk_res = c4.call("assess-household-risk", {
            "asOf": "2026-06-15",
            "netWorthOverrideUsd": usd("1450000.25"),
            "annualHouseholdIncomeUsd": usd("180000.00"),
            "liquidCashOverrideUsd": usd("29999.99"),
            "baselineMonthlySpendUsd": usd("5000.00"),
            "reducedMonthlySpendUsd": usd("4000.00"),
        })
        assert risk_res["complete"] is True
        assert risk_res["umbrella"]["coverageRatioBps"] == 6897
        assert risk_res["umbrella"]["rawNetWorthGapUsd"] == {"status": "known", "value": usd("450000.25")}
        assert risk_res["lifeAndExpiry"]["totalLifeCoverageGapUsd"] == {"status": "known", "value": usd("0.00")}
        assert risk_res["lifeAndExpiry"]["portableLifeCoverageGapUsd"] == {"status": "known", "value": usd("800000.00")}
        assert risk_res["jobLossRunway"]["baselineFullMonths"] == 5
        assert risk_res["jobLossRunway"]["baselineRunwayMonthsHundredths"] == 600
        assert risk_res["jobLossRunway"]["baselineShortfallUsd"] == {"status": "known", "value": usd("0.01")}
        assert risk_res["jobLossRunway"]["meetsBaselineTarget"] is False
        assert risk_res["jobLossRunway"]["meetsReducedTarget"] is True

        # Bad beneficiary bps sum fails closed with JSON Pointer.
        try:
            c4.call("save-insurance-policy", {
                "effectiveAt": "2026-06-01",
                "payload": {
                    "id": "bad-bps",
                    "kind": "term_life",
                    "carrier": "Example Mutual",
                    "policyNumber": "TL-BAD",
                    "employerSponsored": False,
                    "insuredEntityId": "alex",
                    "ownerEntityId": "alex",
                    "coverageAmount": usd("500000.00"),
                    "deductible": usd("0.00"),
                    "annualPremium": usd("500.00"),
                    "renewalDate": "2026-06-01",
                    "termEndDate": "2036-06-01",
                    "beneficiaries": {"primary": [{"entityId": "sam", "bps": 9999}]},
                },
            })
            raise AssertionError("expected invalid_input for 9999 bps")
        except PlanFiError as err:
            assert err.code == "invalid_input" and err.pointer == "/payload/beneficiaries/primary"

        arch_term = c4.call("archive-insurance-policy", {
            "id": "term-port",
            "effectiveAt": "2026-06-15",
            "expectedRevision": "1",
        })
        assert arch_term["status"] == "tombstoned" and arch_term["revision"] == "2"
        assert [p["payload"]["id"] for p in c4.call("list-insurance-policies", {})] == ["term-emp", "umb-1"]

        # C5 Mandate domain end-to-end integration (4 ops: save/get/archive-household-mandate + evaluate-mandate).
        mandate_db = Path(work) / "c5_mandate.sqlite"
        c5 = PlanFiClient(binary=binary, db=str(mandate_db))
        mandate_catalog = c5.catalog(domain="mandate")
        assert [(op["name"], op["householdAccess"]) for op in mandate_catalog] == [
            ("archive-household-mandate", "write"),
            ("evaluate-mandate", "read"),
            ("get-household-mandate", "read"),
            ("save-household-mandate", "write"),
        ]
        mandate_py = subprocess.run(
            [str(binary), "ops", "python", "-domain", "mandate"],
            capture_output=True,
            text=True,
            encoding="utf-8",
            check=True,
        ).stdout
        ast.parse(mandate_py)
        for op_name in (
            "save-household-mandate",
            "get-household-mandate",
            "archive-household-mandate",
            "evaluate-mandate",
        ):
            assert f'"{op_name}"' in mandate_py, (op_name, mandate_py[:200])

        saved_m1 = c5.call("save-household-mandate", {
            "effectiveAt": "2026-01-01",
            "payload": {
                "cashReserveFloor": usd("20000.00"),
                "cashReserveTarget": usd("30000.00"),
                "monthlyInvestTarget": usd("2000.00"),
                "allocationTargets": [
                    {"assetClass": "us_equity", "targetBps": 7000, "bandBps": 500},
                    {"assetClass": "bonds", "targetBps": 3000, "bandBps": 500},
                ],
                "maxSingleStockBps": 1500,
                "minUmbrellaCoverageRatioBps": 10000,
                "taxPriorityOrder": ["emergency_cash", "401k_match", "hsa"],
                "alertMaterialityUsd": usd("500.00"),
                "familyPriorities": ["Maintain 6-month reserve"],
            },
        })
        assert saved_m1["status"] == "active" and saved_m1["revision"] == "1"
        assert saved_m1["payload"]["allocationTargets"][0]["assetClass"] == "bonds"

        saved_m2 = c5.call("save-household-mandate", {
            "effectiveAt": "2026-06-01",
            "expectedRevision": "1",
            "payload": {
                "cashReserveFloor": usd("30000.00"),
                "cashReserveTarget": usd("45000.00"),
                "monthlyInvestTarget": usd("2500.00"),
                "allocationTargets": [
                    {"assetClass": "bonds", "targetBps": 4000, "bandBps": 500},
                    {"assetClass": "us_equity", "targetBps": 6000, "bandBps": 500},
                ],
                "maxSingleStockBps": 1000,
                "minUmbrellaCoverageRatioBps": 15000,
                "taxPriorityOrder": ["emergency_cash", "hsa", "401k_match", "401k_max"],
                "alertMaterialityUsd": usd("500.00"),
                "familyPriorities": [],
            },
        })
        assert saved_m2["status"] == "active" and saved_m2["revision"] == "2"

        assert c5.call("get-household-mandate", {"asOf": "2026-03-15"})["revision"] == "1"
        assert c5.call("get-household-mandate", {})["revision"] == "2"

        eval_res = c5.call("evaluate-mandate", {
            "asOf": "2026-06-15",
            "liquidCashOverrideUsd": usd("45000.00"),
            "netWorthOverrideUsd": usd("1000000.00"),
        })
        assert eval_res["mandateRevision"] == "2"
        assert eval_res["complete"] is True
        assert eval_res["summary"]["totalRules"] == 5
        assert [r["ruleId"] for r in eval_res["rules"]] == [
            "cash_reserve",
            "monthly_invest_target",
            "allocation_targets",
            "max_single_stock",
            "umbrella_coverage",
        ]

        try:
            c5.call("save-household-mandate", {
                "effectiveAt": "2026-06-02",
                "expectedRevision": "2",
                "payload": {
                    "cashReserveFloor": usd("30000.00"),
                    "cashReserveTarget": usd("45000.00"),
                    "monthlyInvestTarget": usd("2500.00"),
                    "allocationTargets": [{"assetClass": "us_equity", "targetBps": 9999, "bandBps": 500}],
                    "maxSingleStockBps": 1000,
                    "minUmbrellaCoverageRatioBps": 10000,
                    "taxPriorityOrder": ["emergency_cash"],
                    "alertMaterialityUsd": usd("500.00"),
                    "familyPriorities": [],
                },
            })
            raise AssertionError("expected invalid_input for 9999 bps")
        except PlanFiError as err:
            assert err.code == "invalid_input" and err.pointer == "/payload/allocationTargets"

        arch_m = c5.call("archive-household-mandate", {
            "effectiveAt": "2026-06-30",
            "expectedRevision": "2",
        })
        assert arch_m["status"] == "tombstoned" and arch_m["revision"] == "3"
        try:
            c5.call("get-household-mandate", {})
            raise AssertionError("expected not_found after archive")
        except PlanFiError as err:
            assert err.code == "not_found"

        # C6 Governance domain end-to-end integration (15 ops + HouseholdState/AuditLog/OpportunityBrief parity).
        gov_db = Path(work) / "c6_governance.sqlite"
        c6 = PlanFiClient(binary=binary, db=str(gov_db))
        assert len(c6.catalog(exclude_deprecated=True)) == 261
        gov_catalog = c6.catalog(domain="governance")
        assert [(op["name"], op["householdAccess"]) for op in gov_catalog] == [
            ("archive-decision-record", "write"),
            ("archive-exception-state", "write"),
            ("commit-change-proposal", "write"),
            ("evaluate-authorization", "read"),
            ("get-change-proposal", "read"),
            ("get-decision-record", "read"),
            ("get-exception-state", "read"),
            ("get-standing-authorization", "read"),
            ("list-change-proposals", "read"),
            ("list-decision-records", "read"),
            ("list-exception-states", "read"),
            ("list-standing-authorizations", "read"),
            ("preview-change-proposal", "read"),
            ("reject-change-proposal", "write"),
            ("revoke-standing-authorization", "write"),
            ("save-decision-record", "write"),
            ("save-exception-state", "write"),
            ("save-standing-authorization", "write"),
            ("stage-change-proposal", "write"),
            ("verify-decision-execution", "read"),
        ]

        c6.call("save-household-entity", {
            "effectiveAt": "2026-06-01",
            "payload": {"id": "alex", "kind": "person", "displayName": "Alex Rivera"},
        })
        c6.call("save-document-ref", {
            "effectiveAt": "2026-06-01",
            "payload": {
                "id": "doc-cpa-letter",
                "kind": "statement",
                "title": "Synthetic CPA Onboarding Letter",
                "uri": "file:///demo/cpa-onboarding-letter.pdf",
                "sha256": "a" * 64,
                "effectiveDate": "2026-06-01",
                "linkedRefs": ["entity:alex"],
            },
        })
        gov_state_before = c6.household_state()

        staged_prop = c6.call("stage-change-proposal", {
            "id": "prop-sdk-01",
            "title": "Stage Ren Rivera from CPA letter",
            "sourceDocumentRefId": "doc-cpa-letter",
            "proposedBy": "extractor:synthetic",
            "effectiveAt": "2026-06-02",
            "operations": [
                {
                    "op": "save-household-entity",
                    "targetRef": {"domain": "household-entity", "keyParts": ["ren"]},
                    "payload": {"id": "ren", "kind": "person", "displayName": "Ren Rivera"},
                }
            ],
        })
        assert staged_prop["proposal"]["status"] == "active" and staged_prop["proposal"]["revision"] == "1"
        assert staged_prop["proposal"]["payload"]["status"] == "pending"
        assert staged_prop["diffPreview"]["valid"] is True and staged_prop["diffPreview"]["operationCount"] == 1

        previewed = c6.call("preview-change-proposal", {"proposalId": "prop-sdk-01"})
        assert previewed["valid"] is True and previewed["proposalId"] == "prop-sdk-01"
        assert c6.call("get-change-proposal", {"id": "prop-sdk-01"})["revision"] == "1"
        assert [p["payload"]["id"] for p in c6.call("list-change-proposals", {"status": "pending"})] == ["prop-sdk-01"]

        gov_state_staged = c6.household_state()
        assert gov_state_staged["changeProposals"]["count"] == 1
        assert gov_state_staged["householdEntities"]["count"] == gov_state_before["householdEntities"]["count"]
        assert gov_state_staged["householdEntities"]["digest"] == gov_state_before["householdEntities"]["digest"]

        committed_prop = c6.call("commit-change-proposal", {
            "id": "prop-sdk-01",
            "expectedRevision": "1",
            "approvedBy": ["alex"],
            "actorEntityId": "alex",
            "effectiveAt": "2026-06-03",
        })
        assert committed_prop["proposal"]["revision"] == "2"
        assert committed_prop["proposal"]["payload"]["status"] == "committed"
        assert len(committed_prop["committedRevisions"]) == 1

        gov_audit = c6.call("audit-log", {"proposalId": "prop-sdk-01"})
        assert len(gov_audit["entries"]) >= 1
        assert gov_audit["entries"][0]["proposalId"] == "prop-sdk-01"
        assert gov_audit["entries"][0]["sourceDocId"] == "doc-cpa-letter"

        c6.call("stage-change-proposal", {
            "id": "prop-sdk-reject",
            "title": "Reject candidate entity",
            "proposedBy": "extractor:synthetic",
            "effectiveAt": "2026-06-03",
            "operations": [
                {
                    "op": "save-household-entity",
                    "targetRef": {"domain": "household-entity", "keyParts": ["jordan"]},
                    "payload": {"id": "jordan", "kind": "person", "displayName": "Jordan Rivera"},
                }
            ],
        })
        rejected_prop = c6.call("reject-change-proposal", {
            "id": "prop-sdk-reject",
            "expectedRevision": "1",
            "rejectedBy": "alex",
            "rejectionReason": "Duplicate intake",
            "actorEntityId": "alex",
            "effectiveAt": "2026-06-04",
        })
        assert rejected_prop["revision"] == "2" and rejected_prop["payload"]["status"] == "rejected"

        gov_state_committed = c6.household_state()
        assert gov_state_committed["householdEntities"]["digest"] != gov_state_before["householdEntities"]["digest"]
        assert gov_state_committed["householdEntities"]["count"] == gov_state_before["householdEntities"]["count"] + 2

        saved_dec = c6.call("save-decision-record", {
            "effectiveAt": "2026-06-01",
            "actorEntityId": "alex",
            "payload": {
                "id": "dec-sdk-401k",
                "title": "Increase 401(k) deferral",
                "status": "approved",
                "category": "retirement",
                "snapshotDigest": gov_state_committed["digest"],
                "summary": "Increase employee deferral to $1,000 per paycheck.",
                "rationale": "Cash reserve exceeds target.",
                "alternatives": [],
                "approvedBy": ["alex"],
                "decidedAt": "2026-06-01",
                "verificationRule": {
                    "kind": "paycheck_actuals",
                    "windowStart": "2026-06-01",
                    "windowEnd": "2026-06-30",
                    "expectedAmount": usd("1000.00"),
                    "tolerance": usd("25.00"),
                    "matchMode": "single",
                    "earnerId": "alex",
                    "metric": "k401_employee_per_paycheck",
                },
            },
        })
        assert saved_dec["status"] == "active" and saved_dec["revision"] == "1"
        assert c6.call("get-decision-record", {"id": "dec-sdk-401k"})["revision"] == "1"
        assert [d["payload"]["id"] for d in c6.call("list-decision-records", {"status": "approved"})] == ["dec-sdk-401k"]

        verified_dec = c6.call("verify-decision-execution", {
            "asOf": "2026-06-15",
            "decisionId": "dec-sdk-401k",
            "paycheckObservations": [
                {
                    "earnerId": "alex",
                    "observedDate": "2026-06-12",
                    "metric": "k401_employee_per_paycheck",
                    "amount": usd("1000.00"),
                }
            ],
        })
        assert len(verified_dec["items"]) == 1 and verified_dec["items"][0]["status"] == "verified"

        arch_dec = c6.call("archive-decision-record", {
            "id": "dec-sdk-401k",
            "expectedRevision": "1",
            "effectiveAt": "2026-06-30",
            "actorEntityId": "alex",
        })
        assert arch_dec["status"] == "tombstoned" and arch_dec["revision"] == "2"

        saved_exc = c6.call("save-exception-state", {
            "effectiveAt": "2026-06-01",
            "actorEntityId": "alex",
            "payload": {
                "fingerprint": "mandate:cash_reserve:warn",
                "status": "snoozed",
                "snoozedUntil": "2026-09-01",
                "note": "Waiting for bonus deposit.",
                "updatedBy": "alex",
            },
        })
        assert saved_exc["status"] == "active" and saved_exc["revision"] == "1"
        assert c6.call("get-exception-state", {"fingerprint": "mandate:cash_reserve:warn"})["revision"] == "1"
        assert [e["payload"]["fingerprint"] for e in c6.call("list-exception-states", {"status": "snoozed"})] == [
            "mandate:cash_reserve:warn"
        ]

        quiet_brief = c6.call("household-opportunity-brief", {"asOf": "2026-06-15", "quietMode": True})
        assert quiet_brief.get("quietSummary", {}).get("enabled") is True, quiet_brief.get("quietSummary")

        try:
            c6.call("save-exception-state", {
                "effectiveAt": "2026-06-02",
                "payload": {
                    "fingerprint": "mandate:cash_reserve:bad",
                    "status": "snoozed",
                    "note": "Missing snoozedUntil must fail closed",
                },
            })
            raise AssertionError("expected invalid_input for missing snoozedUntil")
        except PlanFiError as err:
            assert err.code == "invalid_input" and err.pointer == "/payload/snoozedUntil"

        arch_exc = c6.call("archive-exception-state", {
            "fingerprint": "mandate:cash_reserve:warn",
            "expectedRevision": "1",
            "effectiveAt": "2026-06-30",
            "actorEntityId": "alex",
        })
        assert arch_exc["status"] == "tombstoned" and arch_exc["revision"] == "2"

        # C7 Close & A2 Reconciliation domain end-to-end integration (7 ops + Python codegen + duplicate already_exists).
        close_db = Path(work) / "c7_close.sqlite"
        c7 = PlanFiClient(binary=binary, db=str(close_db))
        full_catalog_parity = c7.catalog()
        assert len(full_catalog_parity) == 268, f"expected 268 registered ops (261 canonical + 7 deprecated aliases), got {len(full_catalog_parity)}"
        close_catalog = c7.catalog(domain="close")
        assert [(op["name"], op["householdAccess"]) for op in close_catalog] == [
            ("archive-close-policy", "write"),
            ("assess-financial-completeness", "read"),
            ("close-month", "write"),
            ("get-close-policy", "read"),
            ("household-deadlines", "read"),
            ("monthly-close-status", "read"),
            ("monthly-close-summary", "read"),
            ("net-worth-bridge", "read"),
            ("preview-household-reconciliation", "read"),
            ("preview-restatement", "read"),
            ("reconcile-household", "write"),
            ("restate-month", "write"),
            ("run-autonomous-cycle", "action-dependent"),
            ("save-close-policy", "write"),
        ]
        close_py = subprocess.check_output(
            [binary, "ops", "python", "-domain", "close"],
            text=True,
        )
        for op in close_catalog:
            assert f'"{op["name"]}"' in close_py, f"Python close declarations missing {op['name']}"

        c7.call("save-household-entity", {
            "effectiveAt": "2026-05-01",
            "payload": {"id": "alex", "kind": "person", "displayName": "Alex Rivera"},
        })
        c7.call("set-opening-cash", {"date": "2026-05-01", "amount": usd("20000.00")})
        c7.call("save-entry", {
            "entry": {
                "id": "rent",
                "kind": "expense",
                "name": "Monthly Rent",
                "amount": usd("2500.00"),
                "frequency": "monthly",
                "startDate": "2026-05-05",
            }
        })
        c7.call("reconcile-month", {"month": "2026-05", "actual": usd("17500.00")})
        c7.call("reconcile-month", {"month": "2026-06", "actual": usd("15000.00")})

        close_status_before = c7.call("monthly-close-status", {"month": "2026-06", "asOf": "2026-07-02"})
        assert close_status_before["status"] == "ready"
        assert close_status_before["canClose"] is True
        assert len(close_status_before["gates"]) == 6

        closed_may = c7.call("close-month", {"month": "2026-05", "asOf": "2026-06-02", "actorEntityId": "alex"})
        assert closed_may["revision"] == "1" and closed_may["status"] == "active"
        closed_june = c7.call("close-month", {"month": "2026-06", "asOf": "2026-07-02", "actorEntityId": "alex"})
        assert closed_june["revision"] == "1" and closed_june["effectiveAt"] == "2026-06-30"

        try:
            c7.call("close-month", {"month": "2026-06", "asOf": "2026-07-03", "actorEntityId": "alex"})
            raise AssertionError("expected already_exists on duplicate close-month")
        except PlanFiError as err:
            assert err.code == "already_exists"

        close_status_after = c7.call("monthly-close-status", {"month": "2026-06", "asOf": "2026-07-02"})
        assert close_status_after["status"] == "closed"
        assert close_status_after["canClose"] is False
        assert close_status_after["changedSinceClose"] is False
        assert close_status_after["closedRecord"]["revision"] == "1"

        bridge_date = c7.call("net-worth-bridge", {"fromDate": "2026-05-31", "toDate": "2026-06-30"})
        assert bridge_date["reconciledToCent"] is True and bridge_date["currency"] == "USD"

        bridge_closed = c7.call("net-worth-bridge", {"fromCloseMonth": "2026-05", "toCloseMonth": "2026-06"})
        assert bridge_closed["reconciledToCent"] is True
        assert bridge_closed["fromCloseMonth"] == "2026-05"
        assert bridge_closed["toCloseMonth"] == "2026-06"

        deadlines = c7.call("household-deadlines", {
            "from": "2026-06-01",
            "through": "2026-12-31",
            "asOf": "2026-06-15",
            "owners": [{"id": "alex", "birthDate": "1953-04-15"}],
        })
        assert deadlines["from"] == "2026-06-01"
        assert deadlines["count"] == len(deadlines["deadlines"]) and deadlines["count"] > 0

        # A2 Reconciliation end-to-end execution (assess -> preview -> reconcile -> idempotent repeat + 7-gate close status).
        recon_db = Path(work) / "a2_reconciliation.sqlite"
        a2 = PlanFiClient(binary=binary, db=str(recon_db))
        a2.call("save-household-entity", {
            "effectiveAt": "2026-05-01",
            "payload": {"id": "alex", "kind": "person", "displayName": "Alex Rivera"},
        })
        a2.call("set-opening-cash", {"date": "2026-05-01", "amount": usd("15000.00")})
        a2.call("reconcile-month", {"month": "2026-06", "actual": usd("15000.00")})
        recon_csv_map = {
            "dateColumn": "Date",
            "dateFormat": "YYYY-MM-DD",
            "payeeColumn": "Merchant",
            "amountColumn": "Amount",
            "referenceColumn": "Reference",
            "currency": "USD",
        }
        a2.call("import-bank-statement", {
            "bankId": "110",
            "accountId": "0001",
            "destination": "checking",
            "csvMapping": recon_csv_map,
            "statement": "Date,Merchant,Amount,Reference\r\n2026-06-05,Internal Savings Transfer,-300.00,chk-py-1\r\n",
        })
        a2.call("import-bank-statement", {
            "bankId": "110",
            "accountId": "0002",
            "destination": "savings",
            "csvMapping": recon_csv_map,
            "statement": "Date,Merchant,Amount,Reference\r\n2026-06-06,Internal Checking Transfer,300.00,sav-py-1\r\n",
        })

        comp = a2.call("assess-financial-completeness", {
            "period": {"from": "2026-06-01", "through": "2026-06-30"},
            "asOf": "2026-07-02",
        })
        assert comp["asOf"] == "2026-07-02"
        assert len(comp["domains"]) == 8

        recon_preview = a2.call("preview-household-reconciliation", {
            "period": {"from": "2026-06-01", "through": "2026-06-30"},
            "asOf": "2026-07-02",
            "actorEntityId": "alex",
        })
        assert recon_preview["dryRun"] is True and recon_preview["applied"] is False
        assert len(recon_preview["bankTransfersPaired"]) == 1

        recon_apply = a2.call("reconcile-household", {
            "period": {"from": "2026-06-01", "through": "2026-06-30"},
            "asOf": "2026-07-02",
            "actorEntityId": "alex",
        })
        assert recon_apply["dryRun"] is False and recon_apply["applied"] is True
        assert len(recon_apply["bankTransfersPaired"]) == 1

        recon_repeat = a2.call("reconcile-household", {
            "period": {"from": "2026-06-01", "through": "2026-06-30"},
            "asOf": "2026-07-02",
            "actorEntityId": "alex",
        })
        assert len(recon_repeat["bankTransfersPaired"]) == 0
        assert recon_repeat["exceptionsOpened"] == 0 and recon_repeat["exceptionsUpdated"] == 0

        seven_gate = a2.call("monthly-close-status", {
            "month": "2026-06",
            "asOf": "2026-07-02",
            "includeCompleteness": True,
        })
        assert len(seven_gate["gates"]) == 7
        assert seven_gate["gates"][6]["code"] == "financial_completeness"
        assert isinstance(seven_gate["completenessSummary"]["status"], str)

        # A1 Sources domain end-to-end integration (7 ops + Python codegen + ingest/coverage/archive lifecycle).
        sources_db = Path(work) / "a1_sources.sqlite"
        a1 = PlanFiClient(binary=binary, db=str(sources_db))
        sources_catalog = a1.catalog(domain="sources")
        assert [(op["name"], op["householdAccess"]) for op in sources_catalog] == [
            ("archive-data-source", "write"),
            ("assess-source-coverage", "read"),
            ("get-data-source", "read"),
            ("ingest-normalized-batch", "action-dependent"),
            ("list-data-sources", "read"),
            ("record-sync-coverage", "write"),
            ("save-data-source", "write"),
        ]
        sources_py = subprocess.check_output(
            [binary, "ops", "python", "-domain", "sources"],
            text=True,
        )
        for op in sources_catalog:
            assert f'"{op["name"]}"' in sources_py, f"Python sources declarations missing {op['name']}"

        saved_src = a1.call("save-data-source", {
            "effectiveAt": "2026-06-01",
            "payload": {
                "id": "synth-checking-feed",
                "name": "Synthetic Checking Feed",
                "kind": "aggregator",
                "providerLabel": "synthetic-aggregator",
                "supportedDomains": ["balances", "transactions"],
                "valuationPolicy": "observed",
                "defaultMaxStaleDays": 7,
                "bindings": [
                    {
                        "targetRef": "bank:sources-checking",
                        "externalAccountId": "ext-checking-001",
                        "bankAccountKind": "deposit",
                        "bankId": "synth-bank",
                        "supportedDomains": ["balances", "transactions"],
                        "domainAuthority": {"balances": 10, "transactions": 10},
                    }
                ],
            },
        })
        assert saved_src["revision"] == "1" and saved_src["status"] == "active"
        assert saved_src["payload"]["id"] == "synth-checking-feed"

        fetched_src = a1.call("get-data-source", {"id": "synth-checking-feed", "asOf": "2026-06-15"})
        assert fetched_src["revision"] == "1" and fetched_src["payload"]["id"] == "synth-checking-feed"

        listed_srcs = a1.call("list-data-sources", {
            "targetRef": "bank:sources-checking",
            "domain": "transactions",
            "kind": "aggregator",
            "includeArchived": False,
        })
        assert [s["payload"]["id"] for s in listed_srcs] == ["synth-checking-feed"]

        cov_rec = a1.call("record-sync-coverage", {
            "sourceId": "synth-checking-feed",
            "domain": "transactions",
            "targetRef": "bank:sources-checking",
            "status": "complete",
            "coveredFrom": "2026-06-01",
            "coveredThrough": "2026-06-15",
            "lastSyncedAt": "2026-06-15T12:00:00Z",
            "newRecordCount": 1,
            "unchangedRecordCount": 0,
            "effectiveAt": "2026-06-15",
        })
        assert cov_rec["revision"] == "1" and cov_rec["payload"]["status"] == "complete"

        batch_body = {
            "sourceId": "synth-checking-feed",
            "conflictPolicy": "fail_closed",
            "importedAt": "2026-06-15T12:05:00Z",
            "effectiveAt": "2026-06-15",
            "bankTransactions": [
                {
                    "externalRecordId": "tx-posted-101",
                    "targetRef": "bank:sources-checking",
                    "status": "posted",
                    "effectiveDate": "2026-06-14",
                    "amount": usd("-42.15"),
                    "payee": "Corner Market",
                    "memo": "Weekly groceries",
                    "observedAt": "2026-06-15T12:00:00Z",
                }
            ],
            "bankBalances": [
                {
                    "externalRecordId": "bal-2026-06-15",
                    "targetRef": "bank:sources-checking",
                    "effectiveDate": "2026-06-15",
                    "balance": usd("4957.85"),
                    "observedAt": "2026-06-15T12:00:00Z",
                }
            ],
            "coverageUpdate": {
                "sourceId": "synth-checking-feed",
                "domain": "balances",
                "targetRef": "bank:sources-checking",
                "status": "complete",
                "coveredFrom": "2026-06-01",
                "coveredThrough": "2026-06-15",
                "lastSyncedAt": "2026-06-15T12:05:00Z",
                "newRecordCount": 1,
            },
        }
        dry_ingest = a1.call("ingest-normalized-batch", {**batch_body, "dryRun": True})
        assert (
            dry_ingest["dryRun"] is True
            and dry_ingest["applied"] is False
            and dry_ingest["ready"] is True
            and dry_ingest["totalItems"] == 2
            and dry_ingest["appliedCount"] == 0
            and dry_ingest["conflictCount"] == 0
        )
        live_ingest = a1.call("ingest-normalized-batch", {**batch_body, "dryRun": False})
        assert (
            live_ingest["dryRun"] is False
            and live_ingest["applied"] is True
            and live_ingest["ready"] is True
            and live_ingest["totalItems"] == 2
            and live_ingest["appliedCount"] == 2
            and live_ingest["conflictCount"] == 0
        )

        cov_assess = a1.call("assess-source-coverage", {
            "asOf": "2026-06-15",
            "evaluatedAt": "2026-06-15T18:00:00Z",
            "windowFrom": "2026-06-01",
            "windowThrough": "2026-06-15",
            "sourceIds": ["synth-checking-feed"],
            "targetRefs": ["bank:sources-checking"],
            "domains": ["balances", "transactions"],
            "includeUnboundTargets": True,
        })
        assert cov_assess["ready"] is True
        assert len(cov_assess["sources"]) == 2
        assert len(cov_assess["targets"]) == 2

        archived_src = a1.call("archive-data-source", {
            "id": "synth-checking-feed",
            "effectiveAt": "2026-06-30",
            "expectedRevision": "1",
        })
        assert archived_src["revision"] == "2" and archived_src["status"] == "tombstoned"
        try:
            a1.call("get-data-source", {"id": "synth-checking-feed"})
            raise AssertionError("expected not_found after archive-data-source")
        except PlanFiError as err:
            assert err.code == "not_found"

        # C8 Packets domain end-to-end integration (household-graph, export-packet, scoped audit-log + Python codegen).
        packets_db = Path(work) / "c8_packets.sqlite"
        c8 = PlanFiClient(binary=binary, db=str(packets_db))
        packets_catalog = c8.catalog(domain="packets")
        assert [(op["name"], op["householdAccess"]) for op in packets_catalog] == [
            ("export-packet", "read"),
            ("household-graph", "read"),
        ]
        packets_py = subprocess.check_output(
            [binary, "ops", "python", "-domain", "packets"],
            text=True,
        )
        ast.parse(packets_py, filename="packets.py")
        for op in packets_catalog:
            assert f'"{op["name"]}"' in packets_py, f"Python packets declarations missing {op['name']}"
        assert "ViewScope: TypeAlias =" in packets_py
        assert 'ScopeProjectionMeta = TypedDict("ScopeProjectionMeta", {' in packets_py
        assert '"policyDigest": NotRequired[str]' in packets_py
        assert 'VisibilityPolicy = TypedDict("VisibilityPolicy", {' in packets_py
        assert 'VisibilityEffectiveRange = TypedDict("VisibilityEffectiveRange", {' in packets_py

        c8.call("save-household-entity", {
            "effectiveAt": "2026-05-01",
            "payload": {"id": "sdk-alex", "kind": "person", "displayName": "Alex Rivera"},
        })
        graph_res = c8.call("household-graph", {"asOf": "2026-06-15", "viewScope": "cpa"})
        assert graph_res["schemaVersion"] == 1
        assert graph_res["scopeMeta"]["viewScope"] == "cpa"
        assert len(graph_res["nodes"]) >= 1

        html_pkt = c8.call("export-packet", {"kind": "spouse", "asOf": "2026-06-15", "format": "html"})
        assert html_pkt["kind"] == "spouse" and html_pkt["format"] == "html"
        assert "Content-Security-Policy" in html_pkt["html"]
        assert len(html_pkt["packetDigest"]) == 64

        scoped_audit = c8.call("audit-log", {"viewScope": "cpa", "limit": 50})
        assert isinstance(scoped_audit["entries"], list)
        try:
            c8.call("export-packet", {"kind": "spouse", "asOf": "2026-06-15", "format": "svg"})
            raise AssertionError("expected invalid_input for svg on spouse")
        except PlanFiError as err:
            assert err.code == "invalid_input" and err.pointer == "/format", (err.code, err.pointer)

        # C10 Goals & BaselinePlan domain end-to-end integration (15 ops + Python codegen).
        goals_db = Path(work) / "c10_goals.sqlite"
        c10 = PlanFiClient(binary=binary, db=str(goals_db))
        goals_catalog = c10.catalog(domain="goals")
        assert [(op["name"], op["householdAccess"]) for op in goals_catalog] == [
            ("archive-baseline-plan", "write"),
            ("archive-household-goal", "write"),
            ("archive-life-event", "write"),
            ("compose-life-events", "read"),
            ("evaluate-baseline-plan", "read"),
            ("evaluate-goal-feasibility", "read"),
            ("get-baseline-plan", "read"),
            ("get-household-goal", "read"),
            ("get-life-event", "read"),
            ("list-baseline-plan-revisions", "read"),
            ("list-household-goals", "read"),
            ("list-life-events", "read"),
            ("save-baseline-plan", "write"),
            ("save-household-goal", "write"),
            ("save-life-event", "write"),
        ]
        goals_py = subprocess.check_output(
            [binary, "ops", "python", "-domain", "goals"],
            text=True,
        )
        ast.parse(goals_py, filename="goals.py")
        for op in goals_catalog:
            assert f'"{op["name"]}"' in goals_py, f"Python goals declarations missing {op['name']}"
        assert "class Plan(TypedDict):" in goals_py or "Plan = TypedDict(" in goals_py

        c10.call("save-household-entity", {
            "effectiveAt": "2026-06-01",
            "payload": {"id": "alex", "kind": "person", "displayName": "Alex Rivera"},
        })
        saved_goal = c10.call("save-household-goal", {
            "effectiveAt": "2026-06-01",
            "payload": {
                "id": "goal-sdk-2034",
                "name": "SDK Tuition Fund",
                "category": "education",
                "status": "active",
                "priority": "important",
                "cadence": "one_time",
                "targetAmount": {"status": "known", "value": usd("75000.00")},
                "targetDate": "2034-09-01",
                "flexibility": {"amountFlexibility": "flexible", "timingFlexibility": "fixed"},
                "fundingSources": [
                    {
                        "sourceKind": "dedicated_cash_override",
                        "sourceRef": "sdk-529",
                        "allocationBps": 10000,
                        "plannedMonthlyContribution": usd("400.00"),
                        "expectedAnnualReturnBps": 600,
                        "overrideBalance": usd("25000.00"),
                    },
                ],
            },
        })
        assert saved_goal["revision"] == "1" and saved_goal["status"] == "active"

        saved_plan = c10.call("save-baseline-plan", {
            "effectiveAt": "2026-06-01",
            "payload": {
                "id": "default",
                "name": "SDK Baseline Plan",
                "status": "active",
                "bindings": {
                    "budgetCashMode": "none",
                    "bindAllActiveGoals": True,
                    "incomeSource": "assumption_only",
                    "expenseSource": "assumption_only",
                },
                "assumptions": {
                    "assumptionsReviewedAt": "2026-06-01",
                    "horizonMonths": 120,
                    "inflationBps": 250,
                    "expectedReturnsBps": {"cashBps": 400, "education529Bps": 600},
                    "assumedMonthlyIncome": usd("11000.00"),
                    "assumedMonthlyExpenses": usd("7500.00"),
                    "assumedMonthlyDebtService": usd("1000.00"),
                },
            },
        })
        assert saved_plan["revision"] == "1" and saved_plan["status"] == "active"

        plan_revs = c10.call("list-baseline-plan-revisions", {"planId": "default"})
        assert len(plan_revs) == 1

        eval_plan = c10.call("evaluate-baseline-plan", {"planId": "default", "asOf": "2026-06-15"})
        assert eval_plan["completeness"] == "complete"
        assert eval_plan["assumptionsStale"] is False
        assert eval_plan["receipt"]["receiptVersion"] == 1

        feas_res = c10.call("evaluate-goal-feasibility", {"planId": "default", "asOf": "2026-06-15"})
        assert feas_res["planId"] == "default"
        assert len(feas_res["goals"]) == 1
        assert feas_res["goals"][0]["goalId"] == "goal-sdk-2034"

        archived_plan = c10.call("archive-baseline-plan", {
            "id": "default",
            "effectiveAt": "2026-06-30",
            "expectedRevision": "1",
        })
        assert archived_plan["revision"] == "2" and archived_plan["status"] == "tombstoned"
        try:
            c10.call("get-baseline-plan", {"planId": "default"})
            raise AssertionError("expected not_found after archive-baseline-plan")
        except PlanFiError as err:
            assert err.code == "not_found"

        # Tax domain end-to-end integration (9 ops + Python codegen + additive downstream fields).
        tax_db = Path(work) / "tax_domain.sqlite"
        tax_client = PlanFiClient(binary=binary, db=str(tax_db))
        tax_catalog = tax_client.catalog(domain="tax")
        assert [(op["name"], op["householdAccess"]) for op in tax_catalog] == [
            ("archive-private-business-k1", "write"),
            ("archive-tax-year-position", "write"),
            ("get-private-business-k1", "read"),
            ("get-tax-year-position", "read"),
            ("list-private-business-k1s", "read"),
            ("list-tax-year-positions", "read"),
            ("project-tax-year-position", "read"),
            ("save-private-business-k1", "write"),
            ("save-tax-year-position", "write"),
        ]
        tax_py = subprocess.check_output(
            [binary, "ops", "python", "-domain", "tax"],
            text=True,
        )
        ast.parse(tax_py, filename="tax.py")
        for op in tax_catalog:
            assert f'"{op["name"]}"' in tax_py, f"Python tax declarations missing {op['name']}"

        tax_client.call("save-household-entity", {
            "effectiveAt": "2026-01-01",
            "payload": {"id": "alex", "kind": "person", "displayName": "Alex Rivera"},
        })
        tax_client.call("save-other-asset", {
            "effectiveAt": "2025-01-01",
            "payload": {
                "id": "cedar-lp",
                "kind": "private_business",
                "name": "Cedar Ventures LP",
                "valuationUsd": usd("146200.75"),
                "valuedAsOf": "2026-06-15",
            },
        })
        tax_client.call("save-document-ref", {
            "effectiveAt": "2026-06-15",
            "payload": {
                "id": "doc-k1-2026",
                "kind": "k1",
                "title": "Cedar LP 2026 K-1",
                "uri": "file:///demo/sdk-cedar-k1-2026.pdf",
                "sha256": "a" * 64,
                "effectiveDate": "2026-06-15",
                "taxYear": 2026,
                "linkedRefs": ["other:cedar-lp"],
            },
        })
        saved_tax_pos = tax_client.call("save-tax-year-position", {
            "effectiveAt": "2026-06-15",
            "actorEntityId": "alex",
            "payload": {
                "taxYear": 2026,
                "filingStatus": "married_joint",
                "priorYearSafeHarbor": {
                    "returnFiled": True,
                    "totalTax": usd("40000.00"),
                    "agi": usd("150000.01"),
                },
                "carryforwards": {
                    "shortTermCapitalLoss": usd("0.00"),
                    "longTermCapitalLoss": usd("1000.00"),
                },
                "estimatedTaxPayments": [
                    {"id": "q1", "jurisdiction": "federal", "quarter": 1, "paymentDate": "2026-04-15", "amount": usd("4000.00")},
                    {"id": "q2", "jurisdiction": "federal", "quarter": 2, "paymentDate": "2026-06-15", "amount": usd("4000.00")},
                ],
                "withholdingSnapshots": [
                    {
                        "id": "w2-alex",
                        "source": "w2",
                        "jurisdiction": "federal",
                        "asOf": "2026-06-15",
                        "taxWithheld": usd("24000.00"),
                    },
                ],
                "estimatedCurrentYearFederalTax": usd("52000.00"),
                "documentRefIds": ["doc-k1-2026"],
            },
        })
        assert saved_tax_pos["revision"] == "1" and saved_tax_pos["status"] == "active"
        assert tax_client.call("get-tax-year-position", {"taxYear": 2026})["payload"]["taxYear"] == 2026
        assert len(tax_client.call("list-tax-year-positions", {"fromTaxYear": 2026, "throughTaxYear": 2026})) == 1

        saved_k1 = tax_client.call("save-private-business-k1", {
            "effectiveAt": "2026-06-15",
            "actorEntityId": "alex",
            "payload": {
                "id": "k1-cedar-2026",
                "assetId": "cedar-lp",
                "taxYear": 2026,
                "entityForm": "partnership_1065",
                "status": "final",
                "activityType": "non_passive",
                "items": {
                    "ordinaryBusinessIncome": usd("48250.50"),
                    "netLongTermCapitalGain": usd("12000.00"),
                    "distributions": usd("35000.00"),
                    "federalTaxWithheld": usd("1500.00"),
                },
                "capitalAccount": {
                    "method": "tax_basis",
                    "beginningCapital": usd("125000.00"),
                    "contributions": usd("0.00"),
                    "currentYearNetIncomeLoss": usd("60250.50"),
                    "distributions": usd("35000.00"),
                    "endingCapital": usd("150250.50"),
                },
                "documentRefIds": ["doc-k1-2026"],
            },
        })
        assert saved_k1["revision"] == "1" and saved_k1["status"] == "active"
        assert tax_client.call("get-private-business-k1", {"id": "k1-cedar-2026"})["payload"]["id"] == "k1-cedar-2026"
        assert len(tax_client.call("list-private-business-k1s", {"taxYear": 2026, "assetId": "cedar-lp"})) == 1

        tax_proj = tax_client.call("project-tax-year-position", {"taxYear": 2026, "asOf": "2026-07-01"})
        assert tax_proj["completeness"] == "complete" and tax_proj["positionFound"] is True
        assert tax_proj["payments"]["federalEstimatedTotal"]["amount"] == "8000.00"
        assert len(tax_proj["documents"]) == 1
        tax_proj_json = json.dumps(tax_proj)
        assert "file:///" not in tax_proj_json and '"uri"' not in tax_proj_json

        # Verify additive downstream contracts on check-paycheck-pace, evaluate-tax-loss-harvesting,
        # household-deadlines, and household-opportunity-brief.
        pace_hydrated = tax_client.call("check-paycheck-pace", {
            "taxYear": 2026,
            "filingStatus": "married_joint",
            "asOf": "2026-07-01",
            "useTaxYearPosition": True,
            "earners": [
                {
                    "id": "alex",
                    "age": 40,
                    "ytdGross": usd("100000.00"),
                    "grossPerPaycheck": usd("7692.31"),
                    "ytdFederalWithholding": usd("18000.00"),
                    "currentFederalWithholdingPerPaycheck": usd("1384.62"),
                    "remainingPayPeriods": 13,
                },
            ],
        })
        assert pace_hydrated["taxYearPositionApplied"]["taxYear"] == 2026
        assert "estimatedTaxPaymentsMade" in pace_hydrated["taxYearPositionApplied"]["hydratedFields"]

        tax_client.call("save-investment-account", {
            "account": {
                "id": "taxable-brok",
                "name": "Joint Brokerage",
                "owners": ["Alex Rivera"],
                "institution": "Vanguard",
                "kind": "brokerage",
                "asOf": "2026-07-01",
                "balance": {"status": "known", "value": usd("15000.00")},
                "holdings": [
                    {
                        "name": "VTI",
                        "symbol": "VTI",
                        "assetClass": "us_equity",
                        "value": usd("15000.00"),
                        "costBasis": usd("20000.00"),
                        "lot": {"id": "lot-vti-1", "acquired": "2024-01-10", "shares": 100},
                    },
                ],
            },
        })
        tax_client.call("save-quotes", {
            "items": [
                {
                    "symbol": "VTI",
                    "price": {"currency": "USD", "amount": "150.00"},
                    "asOf": "2026-07-01T21:00:00Z",
                    "source": "synthetic",
                },
            ],
        })

        tlh_hydrated = tax_client.call("evaluate-tax-loss-harvesting", {
            "taxYear": 2026,
            "filingStatus": "married_joint",
            "ordinaryIncome": usd("200000.00"),
            "asOf": "2026-07-01",
            "useTaxYearPosition": True,
        })
        assert tlh_hydrated["taxYearPositionApplied"]["taxYear"] == 2026
        assert "priorLongTermLossCarryforward" in tlh_hydrated["taxYearPositionApplied"]["hydratedFields"]

        tax_deadlines = tax_client.call("household-deadlines", {
            "from": "2026-01-01",
            "through": "2026-12-31",
            "asOf": "2026-07-01",
            "categories": ["estimated_tax"],
        })
        assert any(it["category"] == "estimated_tax" and isinstance(it.get("paymentStatus"), str) for it in tax_deadlines["deadlines"])

        tax_brief = tax_client.call("household-opportunity-brief", {"asOf": "2026-07-01"})
        assert any(s["section"] == "tax_year_position" for s in tax_brief["sections"])

        arch_k1 = tax_client.call("archive-private-business-k1", {
            "id": "k1-cedar-2026",
            "effectiveAt": "2026-12-31",
            "expectedRevision": "1",
        })
        assert arch_k1["revision"] == "2" and arch_k1["status"] == "tombstoned"
        arch_tax_pos = tax_client.call("archive-tax-year-position", {
            "taxYear": 2026,
            "effectiveAt": "2026-12-31",
            "expectedRevision": "1",
        })
        assert arch_tax_pos["revision"] == "2" and arch_tax_pos["status"] == "tombstoned"
        try:
            tax_client.call("get-tax-year-position", {"taxYear": 2026})
            raise AssertionError("expected not_found after archive-tax-year-position")
        except PlanFiError as err:
            assert err.code == "not_found"

        # C11 Evidence domain end-to-end integration (11 ops + Python codegen + exact-cent + URI-free discovery).
        ev_db = Path(work) / "c11_evidence.sqlite"
        ev_client = PlanFiClient(binary=binary, db=str(ev_db))
        ev_catalog = ev_client.catalog(domain="evidence")
        assert [(op["name"], op["householdAccess"]) for op in ev_catalog] == [
            ("archive-evidence-ref", "write"),
            ("assess-evidence-conflicts", "read"),
            ("discover-missing-evidence", "read"),
            ("get-evidence-ref", "read"),
            ("get-extraction-intake", "read"),
            ("intake-document-extraction", "write"),
            ("list-evidence-refs", "read"),
            ("list-extraction-intakes", "read"),
            ("resolve-evidence-conflict", "write"),
            ("save-evidence-ref", "write"),
            ("verify-evidence-ref", "write"),
        ]
        ev_py = subprocess.check_output(
            [binary, "ops", "python", "-domain", "evidence"],
            text=True,
        )
        ast.parse(ev_py, filename="evidence.py")
        for op in ev_catalog:
            assert f'"{op["name"]}"' in ev_py, f"Python evidence declarations missing {op['name']}"

        ev_client.call("save-household-entity", {
            "effectiveAt": "2026-01-01",
            "payload": {"id": "alex", "kind": "person", "displayName": "Alex Rivera"},
        })
        ev_client.call("save-household-entity", {
            "effectiveAt": "2026-01-01",
            "payload": {"id": "sam", "kind": "person", "displayName": "Sam Rivera"},
        })
        ev_client.call("save-insurance-policy", {
            "effectiveAt": "2026-06-01",
            "payload": {
                "id": "term-20y",
                "kind": "term_life",
                "carrier": "Example Mutual",
                "policyNumber": "TL-2026-0099",
                "employerSponsored": False,
                "insuredEntityId": "alex",
                "ownerEntityId": "alex",
                "coverageAmount": usd("1500000.00"),
                "deductible": usd("500.00"),
                "annualPremium": usd("1420.50"),
                "renewalDate": "2026-06-01",
                "termEndDate": "2046-06-01",
                "beneficiaries": {"primary": [{"entityId": "sam", "bps": 10000}]},
            },
        })
        ev_client.call("save-document-ref", {
            "effectiveAt": "2026-06-15",
            "payload": {
                "id": "doc-policy-dec-2026",
                "kind": "policy_dec",
                "title": "Policy Declarations 2026",
                "uri": "file:///demo/sdk-evidence-canary.pdf",
                "sha256": "a" * 64,
                "effectiveDate": "2026-06-15",
                "linkedRefs": ["policy:term-20y"],
            },
        })

        saved_ev = ev_client.call("save-evidence-ref", {
            "effectiveAt": "2026-06-15",
            "actorEntityId": "alex",
            "payload": {
                "id": "ev-cov-sdk",
                "targetRef": "policy:term-20y",
                "fieldPath": "/coverageUsd",
                "value": {"kind": "usd", "usd": usd("1500000.00")},
                "documentRefId": "doc-policy-dec-2026",
                "locator": {"pageStart": 1, "section": "Declarations"},
                "effectiveDate": "2026-06-15",
                "observedAt": "2026-06-15T12:00:00Z",
                "extractionMethod": "ocr_extraction",
                "qualityState": "unverified_extraction",
                "verificationStatus": "unverified",
            },
        })
        assert saved_ev["revision"] == "1" and saved_ev["payload"]["canonicalValue"] == "usd:150000000"
        assert ev_client.call("get-evidence-ref", {"id": "ev-cov-sdk", "asOf": "2026-06-15"})["payload"]["id"] == "ev-cov-sdk"
        assert len(ev_client.call("list-evidence-refs", {"targetRef": "policy:term-20y"})) == 1

        verified_ev = ev_client.call("verify-evidence-ref", {
            "id": "ev-cov-sdk",
            "action": "verify",
            "verifiedByEntityId": "alex",
            "verifiedAt": "2026-06-16T09:00:00Z",
            "effectiveAt": "2026-06-16",
            "promoteQualityState": "authoritative_observed",
            "expectedRevision": "1",
            "actorEntityId": "alex",
        })
        assert verified_ev["revision"] == "2" and verified_ev["payload"]["verificationStatus"] == "verified"

        arch_ev = ev_client.call("archive-evidence-ref", {
            "id": "ev-cov-sdk",
            "effectiveAt": "2026-06-30",
            "expectedRevision": "2",
            "actorEntityId": "alex",
        })
        assert arch_ev["revision"] == "3" and arch_ev["status"] == "tombstoned"

        intake_res = ev_client.call("intake-document-extraction", {
            "id": "intake-sdk-1",
            "effectiveAt": "2026-06-15",
            "documentRefId": "doc-policy-dec-2026",
            "documentProfile": "insurance_policy",
            "extractionMethod": "llm_extraction",
            "extractionAgent": "local-v1",
            "completeness": "partial",
            "observedAt": "2026-06-15T12:30:00Z",
            "facts": [
                {
                    "targetRef": "policy:term-20y",
                    "fieldPath": "/deductibleUsd",
                    "value": {"kind": "usd", "usd": usd("500.00")},
                    "effectiveDate": "2026-06-15",
                    "locator": {"pageStart": 1, "section": "Summary"},
                },
            ],
        })
        assert intake_res["status"] == "created" and intake_res["createdEvidenceCount"] == 1
        assert ev_client.call("get-extraction-intake", {"id": "intake-sdk-1"})["payload"]["id"] == "intake-sdk-1"
        assert len(ev_client.call("list-extraction-intakes", {"documentRefId": "doc-policy-dec-2026"})) == 1

        ev_client.call("save-evidence-ref", {
            "effectiveAt": "2026-06-15",
            "payload": {
                "id": "ev-prem-a",
                "targetRef": "policy:term-20y",
                "fieldPath": "/annualPremiumUsd",
                "value": {"kind": "usd", "usd": usd("1420.50")},
                "documentRefId": "doc-policy-dec-2026",
                "locator": {"pageStart": 1, "section": "Premium"},
                "effectiveDate": "2026-06-15",
                "observedAt": "2026-06-15T12:00:00Z",
                "extractionMethod": "ocr_extraction",
                "qualityState": "unverified_extraction",
                "verificationStatus": "unverified",
            },
        })
        ev_client.call("save-evidence-ref", {
            "effectiveAt": "2026-06-15",
            "payload": {
                "id": "ev-prem-b",
                "targetRef": "policy:term-20y",
                "fieldPath": "/annualPremiumUsd",
                "value": {"kind": "usd", "usd": usd("1766.17")},
                "documentRefId": "doc-policy-dec-2026",
                "locator": {"pageStart": 2, "section": "Billing"},
                "effectiveDate": "2026-06-15",
                "observedAt": "2026-06-15T12:05:00Z",
                "extractionMethod": "llm_extraction",
                "qualityState": "unverified_extraction",
                "verificationStatus": "unverified",
            },
        })
        assessed_ev = ev_client.call("assess-evidence-conflicts", {
            "asOf": "2026-06-16",
            "targetRefs": ["policy:term-20y"],
        })
        assert assessed_ev["summary"]["conflictingFields"] == 1
        prem_field = next(f for f in assessed_ev["fields"] if f["fieldPath"] == "/annualPremiumUsd")
        assert prem_field["disagreementDeltaUsd"]["amount"] == "345.67"

        resolved_ev = ev_client.call("resolve-evidence-conflict", {
            "targetRef": "policy:term-20y",
            "fieldPath": "/annualPremiumUsd",
            "effectiveDate": "2026-06-15",
            "winningEvidenceId": "ev-prem-a",
            "resolutionPolicy": "human_approval",
            "resolvedByEntityId": "alex",
            "resolvedAt": "2026-06-16T10:00:00Z",
            "effectiveAt": "2026-06-16",
            "promoteQualityState": "authoritative_observed",
            "loserAction": "superseded",
            "reason": "Verified against insurer invoice.",
            "expectedRevisions": {"ev-prem-a": "1", "ev-prem-b": "1"},
        })
        assert resolved_ev["winningEvidence"]["payload"]["id"] == "ev-prem-a"
        assert len(resolved_ev["updatedLosers"]) == 1

        missing_ev = ev_client.call("discover-missing-evidence", {
            "asOf": "2026-06-16",
            "scopes": ["insurance_risk"],
        })
        assert missing_ev["asOf"] == "2026-06-16"
        missing_ev_json = json.dumps(missing_ev)
        assert "file:///" not in missing_ev_json and '"uri"' not in missing_ev_json

        try:
            ev_client.call("get-evidence-ref", {"id": "ev-cov-sdk", "unexpected": True})
            raise AssertionError("expected invalid_input for unknown field")
        except PlanFiError as err:
            assert err.code == "invalid_input"

        # 14. A3 Standing Authorization, ClosePolicy, Immutable Restatement, Summary & Autonomous Cycle smoke parity (all 12 ops).
        a3_db = Path(work) / "a3-sdk.sqlite"
        a3_client = PlanFiClient(binary=binary, db=a3_db)
        a3_client.call("save-household-entity", {
            "effectiveAt": "2026-01-01",
            "payload": {"id": "alex", "kind": "person", "displayName": "Alex Rivera"},
        })
        prohibited_actions = [
            "external_money_movement",
            "institution_beneficiary_change",
            "legal_arrangement_change",
            "mutate_beneficiaries",
            "mutate_close_policy",
            "mutate_estate_instrument",
            "mutate_household_entity",
            "mutate_household_mandate",
            "mutate_ownership_edge",
            "mutate_standing_authorization",
            "mutate_strategic_plan",
            "securities_trade_execution",
        ]
        saved_grant = a3_client.call("save-standing-authorization", {
            "effectiveAt": "2026-04-01",
            "payload": {
                "id": "auth-a3-sdk",
                "title": "A3 SDK Close & Restatement Grant",
                "authorizedActors": ["agent:closer"],
                "limits": {
                    "monthly_close": {},
                    "immaterial_restatement": {"single": usd("50.00"), "cumulative": usd("75.00")},
                },
                "requiredEvidence": {},
                "cumulativePeriod": "monthly",
                "effectiveFrom": "2026-04-01",
                "expiresAt": "2026-12-31",
                "prohibitedActions": prohibited_actions,
                "approvedBy": ["alex"],
            },
        })
        assert saved_grant["revision"] == "1" and saved_grant["payload"]["id"] == "auth-a3-sdk"

        got_grant = a3_client.call("get-standing-authorization", {"id": "auth-a3-sdk", "asOf": "2026-06-05"})
        assert got_grant["revision"] == "1" and got_grant["payload"]["id"] == "auth-a3-sdk"

        listed_grants = a3_client.call("list-standing-authorizations", {
            "actorId": "agent:closer",
            "operationClass": "immaterial_restatement",
            "asOf": "2026-06-05",
        })
        assert len(listed_grants) == 1

        eval_ok = a3_client.call("evaluate-authorization", {
            "grantId": "auth-a3-sdk",
            "actorId": "agent:closer",
            "operationClass": "immaterial_restatement",
            "asOf": "2026-06-05",
            "impact": {"status": "known", "value": usd("-50.00")},
        })
        assert eval_ok["decision"] == "authorized" and eval_ok["trustBoundaryNotice"]

        eval_over = a3_client.call("evaluate-authorization", {
            "grantId": "auth-a3-sdk",
            "actorId": "agent:closer",
            "operationClass": "immaterial_restatement",
            "asOf": "2026-06-05",
            "impact": {"status": "known", "value": usd("-50.01")},
        })
        assert eval_over["decision"] == "requires_explicit_approval"
        assert "exceeds_single_op_materiality" in eval_over["reasonCodes"]

        revoked_grant = a3_client.call("revoke-standing-authorization", {
            "id": "auth-a3-sdk",
            "expectedRevision": "1",
            "revokedAt": "2026-06-06T12:00:00Z",
            "revokedBy": "alex",
            "revocationReason": "SDK smoke revocation",
            "effectiveAt": "2026-06-06",
        })
        assert revoked_grant["revision"] == "2" and revoked_grant["payload"]["revokedAt"] == "2026-06-06T12:00:00Z"

        eval_revoked = a3_client.call("evaluate-authorization", {
            "grantId": "auth-a3-sdk",
            "actorId": "agent:closer",
            "operationClass": "monthly_close",
            "asOf": "2026-06-06",
        })
        assert eval_revoked["decision"] == "denied" and "grant_revoked" in eval_revoked["reasonCodes"]

        saved_policy = a3_client.call("save-close-policy", {
            "effectiveAt": "2026-04-01",
            "payload": {
                "reportingTimezone": "America/New_York",
                "earliestEligibleDay": 2,
                "targetCloseDay": 5,
                "escalationDay": 10,
                "requireFinancialCompleteness": False,
                "allowAuthorizedExceptions": True,
                "quoteMaxAgeDays": 7,
            },
        })
        assert saved_policy["revision"] == "1" and saved_policy["payload"]["reportingTimezone"] == "America/New_York"

        got_policy = a3_client.call("get-close-policy", {"asOf": "2026-06-05"})
        assert got_policy["revision"] == "1" and got_policy["payload"]["targetCloseDay"] == 5

        a3_client.call("set-opening-cash", {"date": "2026-04-01", "amount": usd("60000.00")})
        apr_rec = a3_client.call("reconcile-month", {"month": "2026-04", "actual": usd("60000.00")})
        a3_client.call("close-month", {"month": "2026-04", "asOf": "2026-05-02"})
        a3_client.call("reconcile-month", {
            "month": "2026-04",
            "actual": usd("59960.00"),
            "revision": apr_rec["reconciliation"]["revision"],
        })

        preview_rest = a3_client.call("preview-restatement", {
            "month": "2026-04",
            "asOf": "2026-06-03",
            "cascadeSubsequent": True,
        })
        assert preview_rest["needsRestatement"] is True and preview_rest["canRestate"] is True
        assert is_known(preview_rest["aggregateMaterialityImpact"])
        assert unwrap_observation(preview_rest["aggregateMaterialityImpact"])["amount"] == "40.00"

        restated = a3_client.call("restate-month", {
            "month": "2026-04",
            "expectedRevision": "1",
            "reason": "Late -$40.00 bank fee",
            "approvedBy": ["alex"],
            "cascadeSubsequent": True,
            "asOf": "2026-06-03",
        })
        assert restated["target"]["revision"] == "2"

        summary = a3_client.call("monthly-close-summary", {
            "month": "2026-04",
            "asOfInstant": "2026-06-03T15:00:00Z",
            "deadlineWindowDays": 30,
        })
        assert summary["closeStatus"] == "closed" and summary["closeRevision"] == "2"
        assert summary["resolvedReportingTimezone"] == "America/New_York"
        assert is_known(summary["closingNetWorth"])
        assert unwrap_observation(summary["closingNetWorth"])["amount"] == "59960.00"

        cycle_dry = a3_client.call("run-autonomous-cycle", {
            "month": "2026-04",
            "dryRun": True,
            "asOfInstant": "2026-06-03T15:00:00Z",
        })
        assert cycle_dry["dryRun"] is True and cycle_dry["writesPerformed"] is False
        assert cycle_dry["summary"]["closeRevision"] == "2"

        archived_policy = a3_client.call("archive-close-policy", {
            "effectiveAt": "2026-06-30",
            "expectedRevision": "1",
        })
        assert archived_policy["revision"] == "2" and archived_policy["status"] == "tombstoned"

        print("PASS Python SDK end-to-end integration")


if __name__ == "__main__":
    main()
