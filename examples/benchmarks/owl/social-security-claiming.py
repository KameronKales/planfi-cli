"""Reproduce Owl annual Social Security observations using the pinned wheel."""
import hashlib
from importlib.metadata import version
import json
from pathlib import Path
import sys

from owlplanner.socialsecurity import compute_social_security_benefits

here = Path(__file__).resolve().parent
inputs = json.loads((here / "social-security-claiming-inputs.json").read_bytes())
wheel = Path(sys.argv[1])
assert version("owlplanner") == inputs["owlplanner"]
assert hashlib.sha256(wheel.read_bytes()).hexdigest() == inputs["wheelSHA256"]
observed = {}
for case in inputs["cases"]:
    arguments = {**inputs["arguments"], "ages": case["ages"]}
    if "yobs" in case:
        arguments["yobs"] = case["yobs"]
    annual, _ = compute_social_security_benefits(**arguments)
    observed[case["id"]] = {
        "fullYearMonthlyUSD": {
            year: (annual[:, year - arguments["thisyear"]] / 12).tolist()
            for year in case["fullYears"]
        },
        "householdLifetimeUSD": float(annual.sum())
    }
print(json.dumps(observed, indent=2))
