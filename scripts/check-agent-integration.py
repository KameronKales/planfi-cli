"""Execute the app onboarding walkthrough from the candidate binary's embedded guide."""
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile


def shell_example(guide, title):
    heading = f"## {title}\n"
    section = guide.split(heading, 1)[1].split("\n## ", 1)[0]
    blocks = re.findall(r"^```sh\n(.*?)^```$", section, re.MULTILINE | re.DOTALL)
    if len(blocks) != 1:
        raise ValueError(f"Expected one shell example under {title!r}")
    return blocks[0]


def check(binary, directory):
    link = directory / "planfi"
    link.symlink_to(binary)
    env = {**os.environ, "PATH": f"{directory}:{os.environ['PATH']}", "TMPDIR": str(directory)}
    guide = subprocess.check_output([binary, "guide", "integration"], text=True)

    def run_block(title):
        return subprocess.check_output(
            ["sh", "-eu", "-c", shell_example(guide, title)], cwd=directory, env=env, text=True
        ).splitlines()

    version, catalog = run_block("Check the installed CLI")
    assert version == subprocess.check_output([binary, "version"], text=True).strip()
    access = {entry["name"]: entry["householdAccess"] for entry in json.loads(catalog)["result"]}
    assert access["forecast"] == "none"
    assert access["household-currency-report"] == "read"
    assert access["set-reporting-currency"] == "write"

    replies = [json.loads(line) for line in run_block("Handle incomplete household results")]
    assert all(reply["ok"] for reply in replies)
    reports = [reply["result"] for reply in replies if "netWorth" in reply["result"]]
    expected = [
        ({"status": "unknown", "reason": "no-observed-accounts"}, "0.00", 0),
        ({"status": "known", "value": {"currency": "GBP", "amount": "0.00"}}, "0.00", 0),
        ({"status": "unknown", "reason": "incomplete-inputs"}, "12.50", 1),
        ({"status": "known", "value": {"currency": "GBP", "amount": "28.50"}}, "28.50", 0),
    ]
    assert len(reports) == len(expected)
    for report, (total, subtotal, missing) in zip(reports, expected):
        assert report["netWorth"] == total, report["netWorth"]
        assert report["knownNetWorth"] == {"currency": "GBP", "amount": subtotal}
        assert report["missingAccountCount"] == missing

    failed = subprocess.run(
        [binary, "--json", "--db", str(directory / "invalid.sqlite"), "ops", "household-currency-report"],
        input='{"asOf":"2026-02-30"}', capture_output=True, text=True,
    )
    error = json.loads(failed.stdout)
    assert failed.returncode != 0 and error["ok"] is False
    assert error["error"]["code"] == "invalid_input" and error["error"]["pointer"] == "/asOf"


if __name__ == "__main__":
    binary = Path(sys.argv[1]).resolve(strict=True)
    with tempfile.TemporaryDirectory() as directory:
        check(binary, Path(directory))
    print("Verified installed catalog, observed zero, partial GBP 12.50, full GBP 28.50 and invalid date.")
