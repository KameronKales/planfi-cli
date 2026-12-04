"""Check a proposed 2026 529-to-Roth transfer today, including previous transfers."""
import json
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory


def run(binary):
    baseline = {"mode": "rollover", "taxYear": 2026, "accountOpenedOn": "2011-07-01",
                "firstTransferDate": "2026-06-30", "leftover529Balance": 12000,
                "beneficiaryAge": 25, "beneficiaryEarnedIncome": 10000,
                "rollYears": 2, "yearsToRetirement": 2, "rothGrowthRate": 0.10}
    scenarios = [
        ("before-anniversary", {}, 0, [0, 7500], 8250),
        ("on-anniversary", {"firstTransferDate": "2026-07-01"}, 7500, [7500, 4500], 14025),
        ("previous-transfers", {"firstTransferDate": "2026-07-01", "priorLifetimeRollovers": 34500}, 500, [500], 605),
        ("last-cent", {"firstTransferDate": "2026-07-01", "priorLifetimeRollovers": 34999.99}, 0.01, [0.01], 0.0121),
    ]
    out = {}
    with TemporaryDirectory() as d:
        for name, changed, now, schedule, future in scenarios:
            p = subprocess.run([str(Path(binary).resolve()), "--db", str(Path(d) / "example.sqlite"), "--json",
                                "invest", "calculate", "account-529-optimization", "-"],
                               input=json.dumps({**baseline, **changed}), encoding="utf-8", capture_output=True)
            if p.returncode:
                raise RuntimeError(p.stdout or p.stderr)
            result = json.loads(p.stdout)["result"]["rollover"]
            assert result["availableNow"] == now and result["perYearRollover"] == schedule, result
            assert abs(result["projectedRothValueAtRetirement"] - future) < 1e-6, result
            out[name] = {"availableNow": result["availableNow"], "annualTransfers": result["perYearRollover"],
                         "valueInTwoYears": round(result["projectedRothValueAtRetirement"], 2)}
    return out


if __name__ == "__main__":
    print(json.dumps(run(sys.argv[1]), indent=2))
