#!/usr/bin/env python3
"""Check an extracted release binary on the current OS using a temporary household."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import posixpath
import re
import subprocess
import sys
import tempfile
try:
    import tomllib
except ImportError:  # pragma: no cover - Python < 3.11 fallback
    tomllib = None
from zipfile import ZipFile


def check_security_report_examples(run, work):
    examples = work / "examples"
    holdings = examples / "security-contributions"
    reports = examples / "security-report"
    db = str(work / "security-report.sqlite")

    def operation(database, name, request):
        return json.loads(run("--db", database, "--json", "ops", name, str(request)))["result"]

    operation(db, "save-investment-account", holdings / "opening.json")
    operation(db, "save-investment-account", holdings / "closing.json")
    performance = operation(db, "portfolio-performance", holdings / "request.json")
    if [r["gain"]["amount"] for r in performance["securityAttribution"]["securities"]] != ["15.00", "-5.00"]:
        raise ValueError("Packaged security contribution inputs differ from the expected marks")
    html = run("--db", db, "ops", "security-report", "--html", str(reports / "report.json"))
    if 'data-symbol="A"' not in html or 'data-symbol="B"' not in html or '<script>' not in html:
        raise ValueError("Packaged report guide did not produce the interactive two-security file")
    initial = operation(db, "security-report", reports / "losses.json")
    operation(db, "save-investment-account", holdings / "correction.json")
    corrected = operation(db, "security-report", reports / "losses.json")
    for report, subtotal, symbols in [(initial, "-5.00", ["B"]), (corrected, "0.00", [])]:
        if (report["filteredGain"]["value"]["amount"] != subtotal or
                report["householdGain"]["value"]["amount"] != "10.00" or
                [r["symbol"] for r in report["rows"]] != symbols):
            raise ValueError("Packaged security report did not reproduce both filtered gain decisions")

    timing = examples / "security-personal-return"
    for name, expected in (("early", 0.10014382), ("midyear", 0.13487807), ("late", 0.19950150)):
        personal_db = str(work / f"security-return-{name}.sqlite")
        operation(personal_db, "save-investment-account", timing / "opening.json")
        operation(personal_db, "post-brokerage-trade", timing / f"purchase-{name}.json")
        operation(personal_db, "save-investment-account", timing / f"closing-{name}.json")
        observed = operation(personal_db, "portfolio-performance", timing / "request.json")
        row, = observed["securityAttribution"]["securities"]
        if row["annualizedMoneyWeightedReturn"] != expected:
            raise ValueError(f"Unexpected {name} personal return in the packaged inputs")

    fx = examples / "security-currency"
    for closing, security_gain, cash_gain in (("closing", "-3.00", "-5.00"),
                                              ("after-purchase", "-5.50", "-2.50")):
        db = str(work / f"sterling-{closing}.sqlite")
        operation(db, "set-reporting-currency", fx / "pounds.json")
        operation(db, "save-investment-account", fx / "opening.json")
        if closing == "after-purchase":
            operation(db, "post-brokerage-trade", fx / "buy.json")
        operation(db, "save-investment-account", fx / (closing + ".json"))
        incomplete = operation(db, "currency-security-report", fx / "report.json")
        if incomplete["filteredGain"]["status"] != "unknown":
            raise ValueError("Packaged sterling example claimed a known gain before loading rates")
        operation(db, "save-exchange-rates", fx / "rates.json")
        report = operation(db, "currency-security-report", fx / "report.json")
        row, = report["rows"]
        if (report["currency"], row["gain"]["amount"], report["remainingGain"]["value"]["amount"],
                report["householdGain"]["value"]["amount"]) != ("GBP", security_gain, cash_gain, "-8.00"):
            raise ValueError(f"Packaged sterling guide failed to reconcile the {closing} statement")


def check_forecast_examples(run, home):
    catalog = json.loads(run("ops", "examples"))
    if json.loads(run("--json", "ops", "examples"))["result"] != catalog:
        raise ValueError("Plain and JSON example catalogs differ")
    expected = {"household-rmd": (12, "257800.00"), "care-and-debt": (3, "187090.10"), "monthly-saving": (12, "36187.26"), "mortgage-and-pension": (12, "198203.00"),
                "retire-and-buy": (13, "5900.00"), "one-year-stock-loss": (12, "25000.00"),
                "retirement-account-lifecycle": (49, "36200.00"),
                "staggered-retirement": (396, "0.00")}
    if sorted(entry["name"] for entry in catalog) != sorted(expected):
        raise ValueError(f"Unexpected forecast examples: {catalog}")
    for entry in catalog:
        name = entry["name"]
        if not entry["description"] or "plan" in entry or "request" in entry:
            raise ValueError(f"Invalid example listing: {entry}")
        body = run("ops", "example", name)
        if json.loads(run("--json", "ops", "example", name))["result"] != json.loads(body):
            raise ValueError(f"Envelope for {name} differs from the raw request")
        rows = json.loads(run("--json", "ops", "forecast", body=body))["result"]
        months, closing = expected[name]
        if len(rows) != months + 1 or rows[-1]["month"] != months or rows[-1]["netWorth"]["amount"] != closing:
            raise ValueError(f"Incorrect final balance for {name}: {rows[-1]}")
        if name == "care-and-debt":
            first, second = rows[1:3]
            if (first["workingCareSpending"]["funded"]["amount"], first["debtService"]["paid"]["amount"],
                first["debtService"]["arrears"]["amount"], second["workingCareSpending"]["unmet"]["amount"]) != ("215.00", "20.00", "80.00", "215.00"):
                raise ValueError("Care and debt payments differ from the worked ledger")
        if name == "retirement-account-lifecycle":
            first = rows[37]["rmd"]
            owner_rmds = {account["id"]: account["gross"]["amount"] for account in first["accounts"]}
            if owner_rmds != {"a-traditional": "1000.00", "b-traditional": "0.00"}:
                raise ValueError("First required distributions differ from the worked example")
            if first["grossToday"]["amount"] != "1000.00" or first["voluntaryWithdrawal"]["amount"] != "0.00":
                raise ValueError("First required distribution failed to cover the monthly withdrawal")
        if name == "retire-and-buy":
            balance = {"currency": "USD", "amount": "7866.67"}
            expected_loan = {"goalId": "car", "name": "Car", "balance": balance,
                             "arrears": {"currency": "USD", "amount": "0.00"}}
            if rows[-1]["debtBalance"] != balance or rows[-1]["purchaseLoans"] != [expected_loan]:
                raise ValueError("Typed forecast missed the remaining car loan")
    if run("ops", "example", "monthly-saving") != run("ops", "example"):
        raise ValueError("Named savings sample differs from the default")

    baseline = home / "baseline.json"
    variant = home / "higher-spending.json"
    baseline.write_text(run("ops", "example", "retire-and-buy"), encoding="utf-8")
    report = json.loads(run("--json", "invest", "forecast", str(baseline)))["result"]["data"]["summary"]
    last = report[13]["_num"]
    if (len(report), round(last["cashValue"], 2), round(last["debtBalance"], 2)) != (14, 866.67, 7866.67):
        raise ValueError("Invest forecast missed the first car installment")
    run("invest", "edit", "-file", str(baseline), "-out", str(variant), "desiredAnnualSpend.amount", '"2400.00"')
    rows = json.loads(run("--json", "ops", "forecast", body=variant.read_text(encoding="utf-8")))["result"]
    if len(rows) != 14 or rows[-1]["netWorth"]["amount"] != "5800.00":
        raise ValueError("Edited spending scenario differs from the integration guide")
    comparison = json.loads(run("--json", "invest", "compare", "-decision", str(baseline), str(variant)))["result"]
    if comparison["scenario_minus_baseline"]["minimum_liquidity_usd"] != -1200:
        raise ValueError("Decision comparison differs from the integration guide")


def semver_to_pep440(version):
    match = re.fullmatch(r"([0-9]+\.[0-9]+\.[0-9]+)(?:-(alpha|beta|rc)\.([0-9]+))?", version.strip())
    if not match:
        raise ValueError(f"Unsupported SemVer for PEP 440 conversion: {version!r}")
    base, pre_tag, pre_num = match.groups()
    if not pre_tag:
        return base
    tag_map = {"alpha": "a", "beta": "b", "rc": "rc"}
    return f"{base}{tag_map[pre_tag]}{pre_num}"


def check_packaged_sdk(members, guide_pages, readme, work, exe, env, version):
    required = (
        "sdk/go/transport.go",
        "sdk/go/types.go",
        "sdk/go/ops_gen.go",
        "sdk/go/README.md",
        "sdk/typescript/client.ts",
        "sdk/typescript/package.json",
        "sdk/typescript/tsconfig.json",
        "sdk/typescript/README.md",
        "sdk/python/planfi_client.py",
        "sdk/python/pyproject.toml",
        "sdk/python/README.md",
    )
    missing = [item for item in required if item not in members]
    if missing:
        raise ValueError(f"Packaged binary archive is missing SDK files: {missing}")
    if Path("docs/operation-go.md") not in guide_pages:
        raise ValueError("Packaged binary archive is missing docs/operation-go.md guide")

    ts_pkg = json.loads((work / "sdk/typescript/package.json").read_text(encoding="utf-8"))
    if (ts_pkg.get("name") != "planfi-client"
            or ts_pkg.get("version") != version
            or ts_pkg.get("dependencies") != {}):
        raise ValueError(f"Unexpected packaged TypeScript SDK manifest: {ts_pkg}")
    ts_cfg = json.loads((work / "sdk/typescript/tsconfig.json").read_text(encoding="utf-8"))
    if not isinstance(ts_cfg.get("compilerOptions"), dict):
        raise ValueError(f"Invalid packaged TypeScript tsconfig.json: {ts_cfg}")

    expected_pep440 = semver_to_pep440(version)
    py_toml_text = (work / "sdk/python/pyproject.toml").read_text(encoding="utf-8")
    if tomllib is not None:
        py_project = tomllib.loads(py_toml_text).get("project", {})
        if (py_project.get("name") != "planfi-client"
                or py_project.get("version") != expected_pep440
                or py_project.get("dependencies") != []):
            raise ValueError(f"Unexpected packaged Python SDK manifest: {py_project}")
    else:
        if (f'name = "planfi-client"' not in py_toml_text
                or f'version = "{expected_pep440}"' not in py_toml_text
                or "dependencies = []" not in py_toml_text):
            raise ValueError("Unexpected packaged Python SDK pyproject.toml")

    docs_sdk_links = 0
    pages = {**guide_pages, Path("README.md"): readme}
    for page, contents in pages.items():
        base = page.parent.as_posix()
        for raw in re.findall(r"\]\(([^)#]+)(?:#[^)]*)?\)", contents):
            if "://" in raw or raw.startswith(("mailto:", "#")):
                continue
            resolved = posixpath.normpath(posixpath.join(base, raw)) if base != "." else posixpath.normpath(raw)
            if resolved.startswith("sdk/") or "../sdk/" in raw:
                if resolved not in members:
                    raise ValueError(f"Broken SDK link {raw!r} in packaged {page.as_posix()} -> {resolved}")
                if page.parts and page.parts[0] == "docs":
                    docs_sdk_links += 1
    if docs_sdk_links == 0:
        raise ValueError("Expected packaged docs/ to reference ../sdk/ files")

    probe = (
        "import sys; sys.path.insert(0, sys.argv[1]); "
        "from planfi_client import PlanFiClient; "
        "c = PlanFiClient(binary=sys.argv[2]); "
        "rows = c.forecast(c.sample('forecast')); "
        "assert len(rows) == 13 and rows[12]['netWorth']['amount'] == '36187.26', rows[-1]"
    )
    subprocess.run([sys.executable, "-c", probe, str(work / "sdk/python"), str(exe)],
                   env=env, cwd=work, check=True, timeout=60)


def check_pre_v1_api_contracts(run, work, home, exe, env):
    db = str(home / "api-consistency.sqlite")

    def call_raw(operation, request):
        return run("--json", "--db", db, "ops", operation, body=json.dumps(request))

    def call(operation, request):
        envelope = json.loads(call_raw(operation, request))
        if envelope["apiVersion"] != 1 or not envelope["ok"]:
            raise ValueError(f"Unexpected response for {operation}: {envelope}")
        return envelope["result"]

    expected_aliases = {
        "budget-records": "list-budget-records",
        "merchant-rules": "list-merchant-rules",
        "bank-reconciliations": "list-bank-reconciliations",
        "bank-transfers": "list-bank-transfers",
        "investment-valuations": "list-investment-valuations",
        "loan-register": "get-loan-register",
        "reimbursement-claims": "list-reimbursement-claims",
    }
    catalog = json.loads(run("--json", "ops", "catalog"))["result"]
    seen_aliases = {}
    for entry in catalog:
        name = entry["name"]
        if "deprecatedFor" in entry:
            seen_aliases[name] = entry["deprecatedFor"]
    if seen_aliases != expected_aliases:
        raise ValueError(f"Catalog deprecatedFor mismatch: got {seen_aliases}, want {expected_aliases}")

    # Unified string revisions across domains + pre-v1.0.0 integer request decoding.
    cash_receipt = call("set-opening-cash", {"date": "2024-02-01", "amount": {"currency": "USD", "amount": "1000.00"}})
    if not isinstance(cash_receipt.get("revision"), str) or not cash_receipt["revision"]:
        raise ValueError(f"Expected string revision from set-opening-cash, got {cash_receipt}")
    records = call("list-budget-records", {})
    if not isinstance(records["openingCash"]["value"]["revision"], str):
        raise ValueError("Expected string openingCash revision from list-budget-records")

    sample_plan = json.loads((work / "examples/plan.json").read_text(encoding="utf-8"))
    created = call("create-scenario", {"scenario": "base", "plan": sample_plan})
    if created.get("revision") != "1" or not isinstance(created.get("revision"), str):
        raise ValueError(f"Expected string revision '1' from create-scenario, got {created}")
    linked = call("use-budget-cash", {"scenario": "base", "action": "link", "month": "2024-02", "revision": "1"})
    if linked.get("revision") != "2" or not isinstance(linked.get("revision"), str):
        raise ValueError(f"Expected string revision '2' from use-budget-cash, got {linked}")
    edited = call("edit-scenario", {"scenario": "base", "revision": 2, "path": "years", "value": 10})
    if edited.get("revision") != "3" or not isinstance(edited.get("revision"), str):
        raise ValueError(f"Expected string revision '3' after legacy integer edit-scenario, got {edited}")

    account_req = json.loads((work / "examples/investment-account.json").read_text(encoding="utf-8"))
    saved_account = call("save-investment-account", account_req)
    account_id = saved_account["account"]["id"]
    if not isinstance(saved_account.get("revision"), str) or not saved_account["revision"]:
        raise ValueError(f"Expected string revision from save-investment-account, got {saved_account}")

    saved_loan = call("save-lender-loan", {
        "id": "smoke-loan",
        "date": "2024-02-01",
        "principal": {"currency": "USD", "amount": "5000.00"},
    })
    if not isinstance(saved_loan.get("revision"), str) or not saved_loan["revision"]:
        raise ValueError(f"Expected string revision from save-lender-loan, got {saved_loan}")

    # Byte-identical canonical vs deprecated read-op parity across all 7 pairs.
    parity_checks = [
        ("list-budget-records", "budget-records", {}),
        ("list-merchant-rules", "merchant-rules", {}),
        ("list-bank-reconciliations", "bank-reconciliations", {"destination": "checking"}),
        ("list-bank-transfers", "bank-transfers", {}),
        ("list-investment-valuations", "investment-valuations", {"account": account_id}),
        ("get-loan-register", "loan-register", {"loanId": "smoke-loan", "date": "2024-02-29"}),
        ("list-reimbursement-claims", "reimbursement-claims", {"date": "2024-02-29"}),
    ]
    for canonical, alias, req in parity_checks:
        canonical_bytes = call_raw(canonical, req)
        alias_bytes = call_raw(alias, req)
        if canonical_bytes != alias_bytes:
            raise ValueError(f"Canonical/alias byte parity failed for {canonical} vs {alias}")

    # ForecastReceipt v6 (scenario) and v7 (inventory-linked) replay + v4 rejection.
    v6 = call("saved-forecast-receipt", {"scenario": "base", "months": 12})
    if v6.get("receiptVersion") != 6 or v6.get("scenarioRevision") != "3":
        raise ValueError(f"Expected ForecastReceipt v6 with scenarioRevision '3', got {v6.get('receiptVersion')}/{v6.get('scenarioRevision')!r}")
    v6_replay = json.loads(run("--json", "ops", "replay-forecast", body=json.dumps(v6)))["result"]
    if v6_replay != v6["rows"]:
        raise ValueError("ForecastReceipt v6 replay differed from captured rows")

    taxable_account = call("save-investment-account", {
        "account": {
            "id": "smoke-brokerage",
            "name": "Smoke Brokerage",
            "owners": ["Smoke"],
            "institution": "Example",
            "kind": "brokerage",
            "asOf": "2024-02-29",
            "balance": {
                "status": "known",
                "value": {"currency": "USD", "amount": "25000.00"},
            },
        }
    })
    if taxable_account.get("revision") != "1" or not isinstance(taxable_account.get("revision"), str):
        raise ValueError(f"Expected string revision '1' from save-investment-account, got {taxable_account}")

    v7 = call("saved-forecast-receipt", {"scenario": "base", "months": 12, "accountIds": ["smoke-brokerage"]})
    sources = v7.get("accountSources") or []
    if (v7.get("receiptVersion") != 7
            or v7.get("scenarioRevision") != "3"
            or not sources
            or not isinstance(sources[0].get("revision"), str)
            or not sources[0]["revision"]):
        raise ValueError(f"Expected ForecastReceipt v7 with string revisions, got version={v7.get('receiptVersion')} sources={sources}")
    v7_replay = json.loads(run("--json", "ops", "replay-forecast", body=json.dumps(v7)))["result"]
    if v7_replay != v7["rows"]:
        raise ValueError("ForecastReceipt v7 replay differed from captured rows")

    legacy_v4 = dict(v6, receiptVersion=4)
    rejected = subprocess.run([str(exe), "--json", "ops", "replay-forecast"],
                              input=json.dumps(legacy_v4), capture_output=True, encoding="utf-8",
                              env=env, cwd=home, timeout=30)
    fault = json.loads(rejected.stdout)
    if rejected.returncode != 1 or fault.get("error", {}).get("code") != "incompatible_version":
        raise ValueError(f"Expected incompatible_version for legacy v4 receipt, got {fault}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("release", type=Path, help="Directory containing SHA256SUMS and release ZIPs")
    parser.add_argument("--arch", choices=["amd64", "arm64"], help="Override for translated execution on the same OS")
    parser.add_argument("--assess-publisher", action="store_true",
                        help="Also require platform publisher acceptance on macOS or Windows")
    args = parser.parse_args()
    system = {"Darwin": "darwin", "Linux": "linux", "Windows": "windows"}.get(platform.system())
    arch = args.arch or {"arm64": "arm64", "aarch64": "arm64", "amd64": "amd64",
                         "x86_64": "amd64"}.get(platform.machine().lower())
    if not system or not arch:
        parser.error("unsupported native OS or processor")
    version = (Path(__file__).resolve().parents[1] / "cmd/planfi/VERSION").read_text().strip()
    name = f"planfi-{version}-{system}-{arch}.zip"
    checksums = dict(line.split("  ", 1)[::-1] for line in (args.release / "SHA256SUMS").read_text().splitlines())
    archive = args.release / name
    if hashlib.sha256(archive.read_bytes()).hexdigest() != checksums.get(name):
        raise ValueError(f"Checksum mismatch for {name}")
    with tempfile.TemporaryDirectory(prefix="planfi-smoke-") as directory:
        work = Path(directory)
        home = work / "home"
        bin_dir = work / "bin"
        home.mkdir()
        bin_dir.mkdir()
        exe = bin_dir / ("planfi.exe" if system == "windows" else "planfi")
        with ZipFile(archive) as bundle:
            notices = bundle.read("THIRD-PARTY-NOTICES").decode("utf-8")
            for required in ("Copyright (C) 1993 by Sun Microsystems", "provided that this notice is preserved",
                             "Copyright 2016 the V8 project authors"):
                if required not in notices:
                    raise ValueError("Packaged math attribution is incomplete")
            exe.write_bytes(bundle.read(exe.name))
            forecast_example = Path(bundle.extract("scripts/verification/forecast.py", work))
            accept_example = Path(bundle.extract("scripts/verification/accept_forecast.py", work))
            cash_app_example = Path(bundle.extract("scripts/verification/saved_household.py", work))
            sample_plan = json.loads(bundle.read("examples/plan.json"))
            archived_calendar = json.loads(bundle.read("examples/cash-calendar.json"))
            members = set(bundle.namelist())
            for member in bundle.namelist():
                if member.startswith(("examples/", "scripts/verification/", "sdk/")):
                    bundle.extract(member, work)
            guide_pages = {Path(name): bundle.read(name).decode("utf-8")
                           for name in bundle.namelist() if name.startswith("docs/") and name.endswith(".md")}
            readme = bundle.read("README.md").decode("utf-8")
        exe.chmod(0o700)
        env = dict(os.environ, HOME=str(home), USERPROFILE=str(home), XDG_CONFIG_HOME=str(home),
                   APPDATA=str(home), LOCALAPPDATA=str(home))
        env.pop("PLANFI_DB", None)
        if args.assess_publisher:
            if system == "darwin":
                subprocess.run(["spctl", "--assess", "--type", "execute", str(exe)], check=True)
            elif system == "windows":
                # The literal path is carried in the environment so PowerShell does not parse it as code.
                policy = ("$s = Get-AuthenticodeSignature -LiteralPath $env:PLANFI_SMOKE_EXE; "
                          "Write-Output $s.Status; if ($s.Status -ne 'Valid') { exit 1 }")
                subprocess.run(["powershell.exe", "-NoProfile", "-NonInteractive", "-Command", policy],
                               env=dict(env, PLANFI_SMOKE_EXE=str(exe)), check=True)
            else:
                parser.error("--assess-publisher supports macOS and Windows")


        def run(*cmd, body=""):
            result = subprocess.run([str(exe), *cmd], input=body, text=True, encoding="utf-8",
                                    cwd=home, env=env, capture_output=True, timeout=60)
            if result.returncode:
                raise RuntimeError(f"{cmd} exited {result.returncode}: {result.stdout.strip()} {result.stderr.strip()}")
            return result.stdout

        check_packaged_sdk(members, guide_pages, readme, work, exe, env, version)
        check_pre_v1_api_contracts(run, work, home, exe, env)
        check_security_report_examples(run, work)
        account = (work / "examples/investment-account.json").read_text()
        if json.loads(run("invest", "accounts", "example")) != json.loads(account):
            raise ValueError("Account sample differs from the packaged file")
        account_db = str(work / "accounts.sqlite")
        run("--db", account_db, "--json", "invest", "accounts", "save", "-", body=account)
        listed = json.loads(run("--db", account_db, "--json", "invest", "accounts", "list"))["result"]
        if listed["knownBalanceTotal"]["amount"] != "5400.07":
            raise ValueError("Packaged account inventory total differs from the statement")
        subprocess.run([sys.executable, str(work / "scripts/verification/run-brokerage-trades.py"), str(exe),
                        str(work / "examples/brokerage-trades.json")], env=env, cwd=home, check=True, timeout=60)
        subprocess.run([sys.executable, str(work / "scripts/verification/run-brokerage-dividends.py"), str(exe),
                        str(work / "examples/brokerage-dividends.json")], env=env, cwd=home, check=True, timeout=60)
        subprocess.run([sys.executable, str(work / "scripts/verification/run-fractional-brokerage.py"), str(exe),
                        str(work / "examples/brokerage-dividends.json")], env=env, cwd=home, check=True, timeout=60)
        subprocess.run([sys.executable, str(work / "scripts/verification/run-reviewed-csv.py"), str(exe),
                        *(str(work / "examples" / name) for name in ("bank-noid-first.csv", "bank-noid-overlap.csv",
                                                                     "bank-issuer-reference.csv"))],
                       env=env, cwd=home, check=True, timeout=60)
        subprocess.run([sys.executable, str(work / "examples/benchmarks/verify.py"), str(exe)],
                       env=env, cwd=home, check=True, timeout=120)
        sample_calendar = run("budget", "example", "cash-calendar")
        if json.loads(sample_calendar) != archived_calendar:
            raise ValueError("Calendar sample differs from the copy in the archive")
        daily = json.loads(run("--json", "ops", "project-cash-calendar", body=sample_calendar))["result"]
        breach = daily["reserve"]["breaches"][0]
        if (len(daily["days"]), daily["reserve"]["daysBelow"], breach["peakGap"]["amount"], breach["recoveredOn"]) != (31, 10, "700.00", "2030-01-15"):
            raise ValueError("Daily cash calendar differs from the payday example")
        subprocess.run([sys.executable, str(work / "examples/financial-cases/check_conformance.py"), str(exe)],
                       env=env, cwd=home, check=True, timeout=300)
        subprocess.run([sys.executable, str(Path(__file__).with_name("test-conformance-gate.py").resolve()),
                        str(exe), str(work / "examples/financial-cases")],
                       env=env, cwd=home, check=True, timeout=360)
        check_forecast_examples(run, home)
        decisions = json.loads(subprocess.check_output(
            [sys.executable, str(work / "scripts/verification/staggered_retirement.py"), str(exe)],
            env=env, cwd=home, timeout=120))
        base = decisions["retire-62-65"]
        later = decisions["retire-62-66"]
        if (base["firstCashDrawMonth"], base["firstShortfallMonth"], base["retirementSpending"]["unmet"]["amount"],
            later["monthsWithShortfall"], later["closingNetWorth"]["amount"]) != (345, 359, "67053.01", 0, "48325.47"):
            raise ValueError("Packaged scenario workflow disagrees with the retirement guide")
        subprocess.run([sys.executable, str(work / "examples/financial-cases/verify.py"), str(exe)],
                       env=env, cwd=home, check=True, timeout=120)
        if run("version").strip() != f"planfi {version}":
            raise ValueError("Executable and archive release versions differ")
        welcome = run("--interactive", body="4\n5\n")
        if "Welcome to PlanFi" not in welcome or "--json version" not in welcome:
            raise ValueError("Guided launcher did not show app instructions")
        reply = json.loads(run("--json", "version"))
        if reply != {"apiVersion": 1, "ok": True, "result": {"version": version}}:
            raise ValueError("Unexpected application contract")
        blocked = subprocess.run([str(exe), "--json", "budget", "start"], input="",
                                 text=True, cwd=home, env=env, capture_output=True, timeout=5)
        if blocked.returncode != 1 or json.loads(blocked.stdout)["error"]["code"] != "interactive_required":
            raise ValueError("Machine invocation failed to reject a guided command")
        demo_db = home / "demo-must-not-create.sqlite"
        demo = json.loads(run("--json", "--db", str(demo_db), "demo", "-extra", "0"))
        if demo_db.exists() or not demo["ok"] or demo["result"]["difference"] != 0:
            raise ValueError("The sample projection must run independently of a household")
        if "$30,873" not in run("demo"):
            raise ValueError("The demo no longer matches the published ten-year example")
        for page, contents in guide_pages.items():
            if page.parent == Path("docs/walkthroughs"):
                topic = ["example", page.stem]
            else:
                topic = ["start" if page.stem == "README" else page.stem]
            if run("--db", str(demo_db), "guide", *topic) != contents:
                raise ValueError(f"Offline guide differs from archived guide: {page}")
        for day, expected in [(15, -20000), (3, 130000), (5, 130000)]:
            result = json.loads(run("--json", "--db", str(demo_db), "demo", "budget", "-payday", str(day)))["result"]
            if result["rent_day_closing_cents"] != expected or result["month_end_closing_cents"] != 130000:
                raise ValueError("Budget demo differs from the documented payday example")
        if demo_db.exists():
            raise ValueError("A first-run example wrote to the household database")
        integration = subprocess.run([sys.executable, str(forecast_example), str(exe)],
                                     env=env, cwd=home, capture_output=True, text=True, timeout=60, check=True)
        if integration.stdout.splitlines() != ["Opening net worth: $30,000.00", "After 12 months:   $36,187.26"]:
            raise ValueError("Packaged Python example differs from the developer quickstart")
        subprocess.run([sys.executable, str(cash_app_example), str(exe)],
                       env=env, cwd=home, check=True, timeout=90)
        subprocess.run([sys.executable, str(accept_example), str(exe)],
                       env=env, cwd=home, check=True, timeout=90)
        # Exercise the public typed contract through a real installed executable.
        typed_db = home / "typed.sqlite"
        def typed(operation, request):
            result = json.loads(run("--json", "--db", str(typed_db), "ops", operation, body=json.dumps(request)))
            if result["apiVersion"] != 1 or not result["ok"]:
                raise ValueError(f"Invalid typed response for {operation}")
            return result["result"]

        period = {"month": "2024-02"}
        empty_records = typed("budget-records", {})
        if empty_records != {"openingCash": {"status": "unknown"}, "entries": []}:
            raise ValueError("Missing opening cash must be explicitly unknown")
        if typed("budget-month", period)["closing"] != {"status": "unknown"}:
            raise ValueError("Unknown opening cash became a monetary value")
        def usd(amount):
            return {"currency": "USD", "amount": amount}
        typed("set-opening-cash", {"date": "2024-02-01", "amount": usd("0.00")})
        if typed("budget-month", period)["closing"] != {"status": "known", "value": usd("0.00")}:
            raise ValueError("Observed zero was lost")
        recorded = typed("budget-records", {})["openingCash"]
        if (recorded["status"] != "known" or recorded["value"]["amount"] != usd("0.00")
                or not recorded["value"]["revision"] or recorded["value"]["date"] != "2024-02-01"):
            raise ValueError("Recorded opening zero lost its evidence")
        typed("save-entry", {"entry": {"id": "pay", "name": "Pay", "frequency": "once", "kind": "income",
                                       "startDate": "2024-02-29", "amount": usd("1100.07")}})
        sample = json.loads(run("ops", "example"))
        if json.loads(run("invest", "example", "plan")) != sample_plan or sample != {"plan": sample_plan, "months": 12}:
            raise ValueError("Packaged plan, Invest example and application example disagree")
        bare_rows = typed("forecast", sample_plan)
        if len(bare_rows) != 13 or bare_rows != typed("forecast", sample):
            raise ValueError("Bare and wrapped forecast inputs produced different rows")
        if bare_rows[0]["netWorth"] != usd("30000.00") or bare_rows[-1]["netWorth"] != usd("36187.26"):
            raise ValueError("Packaged sample balances differ from the quickstart")
        for request, flags in [(sample_plan, ["-monthly", "-months", "12"]), (sample, [])]:
            report = json.loads(run("--json", "--db", str(typed_db), "invest", "forecast", *flags, "-",
                                    body=json.dumps(request)))["result"]
            values = [row["_num"] for row in report["data"]["summary"]]
            if len(values) != len(bare_rows):
                raise ValueError("Invest forecast horizon differs from ops forecast")
            for native, row in zip(values, bare_rows):
                for source, target in [("cashValue", "cash"), ("totalNetWorth", "netWorth"),
                                       ("liquidNetWorth", "liquidNetWorth")]:
                    if usd(f"{native[source]:.2f}") != row[target]:
                        raise ValueError(f"Forecasts differ in {target} at month {row['month']}")
        typed("create-scenario", {"scenario": "base", "plan": sample["plan"]})
        link = typed("use-budget-cash", {"scenario": "base", "action": "link", "month": "2024-02", "revision": "1"})
        if link != {"revision": "2", "scenario": "base", "linked": True, "observation": {"status": "known", "value": {
                "kind": "projected", "selector": "2024-02", "asOf": "2024-02-29", "amount": usd("1100.07")}}}:
            raise ValueError("Budget link lost its dated cash evidence")
        closing = typed("budget-month", period)["closing"]
        review_cash = typed("review", {"scenario": "base", "asOf": "2024-02-29"})["cash"]
        saved_cash = typed("saved-forecast", {"scenario": "base", "months": 1})[0]["cash"]
        if closing != {"status": "known", "value": usd("1100.07")} or review_cash != saved_cash or saved_cash != closing["value"]:
            raise ValueError("Linked cash changed units between operations")
        capture = typed("saved-forecast-receipt", {"scenario": "base", "months": 12})
        if (capture["receiptVersion"] != 6 or capture["scenarioRevision"] != "2"
                or not capture["integrityDigest"].startswith("sha256:")
                or capture["effectivePlan"]["cash"]["initialValue"] != usd("1100.07")):
            raise ValueError("Receipt lacks the effective canonical plan and linked cash")
        typed("set-opening-cash", {"date": "2024-02-01", "amount": usd("10.00"),
                                   "revision": recorded["value"]["revision"]})
        if typed("saved-forecast", {"scenario": "base", "months": 12})[0]["cash"] != usd("1110.07"):
            raise ValueError("The live forecast did not reflect the Budget edit")
        replay = json.loads(run("--json", "ops", "replay-forecast", body=json.dumps(capture)))["result"]
        if len(replay) != 13 or replay != capture["rows"]:
            raise ValueError("Replayed balances differ from the original capture")
        # Errors must be machine-readable even when the caller only has the installed executable.
        for operation, body, expected_code in [
            (["invest", "forecast", "-monthly", "-months", "1", "-"], '{"age":"forty"}', "invalid_input"),
            (["ops", "set-opening-cash"], '{"date":"2024-02-01","amount":null}', "invalid_input"),
            (["ops", "set-opening-cash"], '{"date":"2024-02-01","amount":{"currency":"USD","amount":"1.005"}}', "invalid_input"),
            (["budget", "monthly-overview", "-"], '{"month":"2024-13"}', "command_failed"),
            (["review", "-plan", "missing", "-as-of", "2024-01-31"], "", "command_failed"),
        ]:
            process = subprocess.run([str(exe), "--json", "--db", str(home / "contract.sqlite"), *operation],
                                     input=body, capture_output=True, encoding="utf-8", env=env, cwd=home, timeout=30)
            fault = json.loads(process.stdout)
            if (process.returncode != 1 or fault["apiVersion"] != 1 or fault["ok"] is not False
                    or fault["error"]["code"] != expected_code or "result" in fault):
                raise ValueError(f"Expected {expected_code} failure for {operation}, got {fault}")
        bundled = json.loads(run("data", "history"))
        if bundled["provider"] != "bundled" or bundled["equity_months"] != bundled["bond_months"] or bundled["equity_months"] < 1800:
            raise ValueError("Packaged stock and bond history is incomplete")
        run("invest", "quote", "-as-of", "2024-04-15", "EXAMPLE", "42.50")
        quote = json.loads(run("data", "quotes", "-symbols", "EXAMPLE"))[0]
        if quote["price"] != 42.5 or quote["source"] != "manual" or not quote["asOf"].startswith("2024-04-15T"):
            raise ValueError("Dated stock valuation did not persist")
        if not json.loads(run("data", "tax"))["supportedTaxYears"]:
            raise ValueError("Packaged tax rules missing")
        run("invest", "start", body="40\n65\n90\n25000\n5000\n300\n36000\n5\n2\n")
        def cash():
            return json.loads(run("invest", "extract", "@"))["cash"]["initialValue"]
        if cash() != usd("5000.00"):
            raise ValueError("Independent Invest scenario did not reopen")
        run("budget", "set-starting-cash", "-", body='{"as_of":"2024-01-01","cash_cents":12345}')
        run("invest", "use-budget-cash", "-month", "opening", "-link")
        if cash() != usd("123.45"):
            raise ValueError("Budget and Invest did not share the selected balance")
        run("invest", "forecast", "@")
        run("invest", "use-budget-cash", "-unlink")
        if cash() != usd("5000.00"):
            raise ValueError("Unlink did not restore the independent balance")
        saved = json.loads(run("review", "-save", "-as-of", "2024-04-30", "-cash", "5500", "-format", "json"))
        if saved["openingBalancesUSD"]["cashValue"] != 5500:
            raise ValueError("Review did not capture the cash observation")
        if json.loads(run("review", "-replay", "2024-04-30", "-format", "json")) != saved:
            raise ValueError("Replay differed from captured household review")
        backup = home / "household backup.sqlite"
        receipt = json.loads(run("data", "backup", str(backup)))
        verified = json.loads(run("data", "verify", str(backup)))
        if receipt != verified or verified["records"]["scenario"] != 1 or verified["records"]["plan"] < 1:
            raise ValueError("Household backup verification did not preserve both apps")
        if system != "windows" and backup.stat().st_mode & 0o777 != 0o600:
            raise ValueError("Backup access is not restricted to its owner")
        missing = home / "absent.sqlite"
        probe = subprocess.run([str(exe), "data", "verify", str(missing)], cwd=home, env=env,
                               capture_output=True, timeout=60)
        if probe.returncode == 0 or missing.exists():
            raise ValueError("Verification accepted or created a missing backup")
        # Insist the test household was stored in this run's private directory.
        db = Path(json.loads(run("data", "list"))["path"])
        if not db.is_file() or home.resolve() not in db.resolve().parents:
            raise ValueError("Unexpected smoke-test database path")
    print(f"Passed {system}/{arch} packaged first-run smoke test ({version})")


if __name__ == "__main__":
    main()
