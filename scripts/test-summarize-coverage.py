"""Unit tests for scripts/summarize-coverage.py."""
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile
import unittest

MOD = runpy.run_path(str(Path(__file__).with_name("summarize-coverage.py")))
PARSE = MOD["parse_coverprofile"]
FORMAT = MOD["format_markdown"]
SCRIPT = Path(__file__).with_name("summarize-coverage.py")


class CoverageSummaryTests(unittest.TestCase):
    def test_merges_cross_package_blocks_and_computes_percentages(self):
        profile = "\n".join([
            "mode: set",
            "github.com/KameronKales/planfi-cli/planning/a.go:1.1,5.2 4 0",
            "github.com/KameronKales/planfi-cli/planning/a.go:1.1,5.2 4 1",
            "github.com/KameronKales/planfi-cli/planning/a.go:7.1,9.2 2 0",
            "github.com/KameronKales/planfi-cli/root.go:1.1,3.2 4 1",
        ]) + "\n"
        summary = PARSE(profile)
        self.assertEqual(summary["total_hit_statements"], 8)
        self.assertEqual(summary["total_statements"], 10)
        self.assertEqual(summary["total_coverage_pct"], 80.0)
        by_pkg = {row["package"]: row for row in summary["packages"]}
        self.assertEqual(by_pkg["planning"]["coverage_pct"], 66.67)
        self.assertEqual(by_pkg["."]["coverage_pct"], 100.0)
        md = FORMAT(summary, min_total=70.0)
        self.assertIn("80.00%", md)
        self.assertIn("[PASS]", md)

    def test_cli_enforces_min_total_floor(self):
        profile = "mode: set\ngithub.com/KameronKales/planfi-cli/cli/a.go:1.1,2.2 10 5\ngithub.com/KameronKales/planfi-cli/cli/b.go:1.1,2.2 10 0\n"
        with tempfile.TemporaryDirectory() as td:
            prof = Path(td) / "cov.out"
            out_json = Path(td) / "cov.json"
            prof.write_text(profile)
            ok = subprocess.run([sys.executable, str(SCRIPT), str(prof), "--min-total", "50", "--json-out", str(out_json)],
                                capture_output=True, text=True)
            self.assertEqual(ok.returncode, 0, ok.stderr)
            self.assertTrue(out_json.exists())
            fail = subprocess.run([sys.executable, str(SCRIPT), str(prof), "--min-total", "70"],
                                  capture_output=True, text=True)
            self.assertNotEqual(fail.returncode, 0)
            self.assertIn("below required floor", fail.stderr)

    def test_rejects_invalid_profiles(self):
        for bad in ("", "no-header\n", "mode: set\n", "mode: set\nbad-line\n"):
            with self.assertRaises(ValueError):
                PARSE(bad)


if __name__ == "__main__":
    unittest.main()
