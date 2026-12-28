"""Run the commands shown by the embedded guides and check their release inputs."""
import argparse
import json
import os
from pathlib import Path
import re
import subprocess
from tempfile import TemporaryDirectory

ROOT = Path(__file__).resolve().parents[1]
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("binary", type=Path)
binary = parser.parse_args().binary.resolve()

# References to contributor conformance checks or build tooling belong in their own guides.
runner = re.compile(r"(?:python[23]?|py -3|node|ruby|bash|sh)\s+(?:\S*/)?(?:examples/)?[\w-]+\.(?:py|[cm]?js|rb|sh)\b|\]\([^)]*examples/[^)]*\.py\)")
for page in [ROOT / "README.md", *(ROOT / "docs").rglob("*.md")]:
    rel = page.relative_to(ROOT).as_posix()
    if rel != "docs/releases.md" and not rel.startswith("docs/adr/") and runner.search(page.read_text()):
        raise SystemExit(f"Show the CLI command directly in {rel}")
if list((ROOT / "examples").glob("*.py")):
    raise SystemExit("Keep one-off assertion scripts with the internal verification tools.")

requests = ROOT / "examples/retirement-spending"
with TemporaryDirectory() as folder:
    db = Path(folder) / "household.sqlite"

    def operation(name, request):
        output = subprocess.check_output([binary, "--db", db, "--json", "ops", name, requests / (request + ".json")])
        return json.loads(output)["result"]

    operation("import-bank-statement", "statement")
    for close in ("january-close", "february-close"):
        operation("finish-bank-reconciliation", close)
    quote = operation("retirement-spending-baseline", "groceries")
    assert (quote["observedNet"]["amount"], quote["desiredAnnualSpend"]["amount"]) == ("1050.00", "6300.00")
    assert operation("retirement-spending-baseline", "through-march")["status"] == "incomplete"
    operation("finish-bank-reconciliation", "march-close")
    assert operation("retirement-spending-baseline", "through-march")["desiredAnnualSpend"]["amount"] == "4200.00"
    assert operation("forecast", "forecast")[1]["retirementSpending"]["funded"]["amount"] == "525.00"

    for path in sorted((ROOT / "docs/walkthroughs").glob("*.md")):
        guide = subprocess.check_output([binary, "guide", "example", path.stem])
        if guide != path.read_bytes():
            raise SystemExit(f"Embedded walkthrough differs from {path.name}")
        blocks = re.findall(rb"^```sh\n(.*?)^```$", guide, re.MULTILINE | re.DOTALL)
        if not blocks:
            raise SystemExit(f"No CLI commands in {path.name}")
        with TemporaryDirectory() as work:
            (Path(work) / "planfi").symlink_to(binary)
            if path.stem == "retirement-spending-baseline":
                (Path(work) / "household.sqlite").symlink_to(db)
            subprocess.run(["sh", "-eu"], input=b"\n".join(blocks), cwd=work,
                           env={**os.environ, "TMPDIR": work}, stdout=subprocess.DEVNULL, check=True)
        print(f"PASS {path.stem}", flush=True)
