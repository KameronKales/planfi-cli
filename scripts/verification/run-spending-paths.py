"""Exercise two explicit sets of real monthly returns using an offline PlanFi CLI."""
import argparse
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def compare(binary, fixture):
    with TemporaryDirectory() as temp:
        database = Path(temp) / "unused.sqlite"
        def assess(request):
            proc = subprocess.run([binary, "--db", database, "--json", "ops", "assess-spending-paths"],
                                  input=json.dumps(request), text=True, capture_output=True)
            if proc.returncode:
                raise RuntimeError(proc.stdout or proc.stderr)
            return json.loads(proc.stdout)["result"]

        query = json.loads(fixture.read_text())
        results = {}
        for name, ids in [("two", {"LH", "HL"}), ("four", {"LL", "LH", "HL", "HH"})]:
            result = assess({**query, "paths": [p for p in query["paths"] if p["id"] in ids]})
            results[name] = {"funded": result["fundedCount"], "total": result["pathCount"],
                             "meanAll": result["meanUnpaidAll"]["amount"], "meanFailed": result["meanUnpaidFailed"]["amount"],
                             "worst": result["worstUnpaid"]["amount"], "worstPathIds": result["worstPathIds"]}
        assert results["two"] == {"funded": 1, "total": 2, "meanAll": "1.25", "meanFailed": "2.50",
                                  "worst": "2.50", "worstPathIds": ["LH"]}
        assert results["four"] == {"funded": 2, "total": 4, "meanAll": "9.13", "meanFailed": "18.25",
                                    "worst": "34.00", "worstPathIds": ["LL"]}
        assert not database.exists()
        return results

if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("fixture", type=Path, nargs="?", default=(Path(__file__).resolve().parents[2] / "examples").joinpath("spending-return-paths.json"))
    args = parser.parse_args()
    print(json.dumps(compare(args.binary.resolve(), args.fixture), indent=2))
