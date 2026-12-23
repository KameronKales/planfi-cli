"""Offline unit and regression tests for scripts/check-calculation-note.py."""
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile
import unittest

SCRIPT = Path(__file__).with_name("check-calculation-note.py")
MOD = runpy.run_path(str(SCRIPT))


class ChangesetFrontmatterValidationTests(unittest.TestCase):
    def setUp(self):
        self.validate = MOD["validate_changeset_frontmatter"]
        self.packages = {"planfi-cli"}

    def test_rejects_b027c94_unknown_package_bump(self):
        # Exact regression from commit b027c94 (incidents #1080 / #1081).
        raw = (
            b"---\n"
            b"bump: minor\n"
            b"---\n\n"
            b"Detect multiple same-day recurring streams.\n\n"
            b"Calculation impact: Single-stream merchants unchanged.\n"
        )
        err = self.validate(Path(".changeset/multi-policy-recurring-streams.md"), raw, self.packages)
        self.assertIsNotNone(err)
        self.assertIn("bump", err)
        self.assertIn("planfi-cli", err)

    def test_rejects_unknown_package_quoted(self):
        raw = b'---\n"planfi": patch\n---\n\nFix bug.\n'
        err = self.validate(Path(".changeset/wrong-pkg.md"), raw, self.packages)
        self.assertIsNotNone(err)
        self.assertIn("planfi", err)

    def test_rejects_invalid_bump_type(self):
        for bad in (
            b'---\n"planfi-cli": feature\n---\n\nSummary.\n',
            b'---\n"planfi-cli": Minor\n---\n\nSummary.\n',
            b'---\n"planfi-cli": ""\n---\n\nSummary.\n',
            b'---\n"planfi-cli":\n---\n\nSummary.\n',
        ):
            err = self.validate(Path(".changeset/bad-bump.md"), bad, self.packages)
            self.assertIsNotNone(err, f"Expected error for {bad!r}")

    def test_rejects_missing_or_unclosed_frontmatter_and_bom(self):
        for bad in (
            b'"planfi-cli": minor\n\nSummary.\n',
            b'---\n"planfi-cli": minor\n\nSummary without closing fence.\n',
            b'\xef\xbb\xbf---\n"planfi-cli": minor\n---\n\nBOM breaks parser.\n',
            b'---\n---\n\nEmpty frontmatter.\n',
            b'---\n\n---\n\nBlank frontmatter.\n',
        ):
            err = self.validate(Path(".changeset/bad-fence.md"), bad, self.packages)
            self.assertIsNotNone(err, f"Expected error for {bad!r}")

    def test_rejects_malformed_yaml_and_duplicate_keys(self):
        for bad in (
            b'---\n- "planfi-cli": minor\n---\n\nList not mapping.\n',
            b'---\n"planfi-cli: minor\n---\n\nUnclosed quote.\n',
            b'---\n"planfi-cli": minor\n"planfi-cli": patch\n---\n\nDuplicate key.\n',
            b'---\nnot a mapping\n---\n\nBare text.\n',
        ):
            err = self.validate(Path(".changeset/bad-yaml.md"), bad, self.packages)
            self.assertIsNotNone(err, f"Expected error for {bad!r}")

    def test_accepts_valid_frontmatter_variants(self):
        for good in (
            b'---\n"planfi-cli": minor\n---\n\nSummary.\n',
            b"---\n'planfi-cli': patch\n---\n\nSummary.\n",
            b"---\nplanfi-cli: major\n---\n\nSummary.\n",
            b'---\r\n"planfi-cli": minor\r\n---\r\n\r\nWindows CRLF.\r\n',
            b'---\n# comment\n"planfi-cli": patch\n---\n\nWith comment.\n',
        ):
            err = self.validate(Path(".changeset/good.md"), good, self.packages)
            self.assertIsNone(err, f"Unexpected error for {good!r}: {err}")


class CheckCalculationNoteCLITests(unittest.TestCase):
    def _git(self, cwd, *args):
        return subprocess.check_output(["git", *args], cwd=cwd, text=True).strip()

    def _init_repo(self, root: Path):
        self._git(root, "init")
        self._git(root, "config", "user.email", "test@example.com")
        self._git(root, "config", "user.name", "Test")
        (root / "package.json").write_text('{"name": "planfi-cli", "version": "0.1.0-rc.28"}\n')
        (root / ".changeset").mkdir()
        (root / ".changeset" / "README.md").write_text("# Changesets\n")
        (root / ".changeset" / "existing.md").write_text('---\n"planfi-cli": patch\n---\n\nExisting.\n')
        (root / "README.md").write_text("# PlanFi\n")
        self._git(root, "add", ".")
        self._git(root, "commit", "-m", "base")
        return self._git(root, "rev-parse", "HEAD")

    def _run_script(self, cwd: Path, base: str):
        return subprocess.run(
            [sys.executable, str(SCRIPT), base],
            cwd=cwd,
            capture_output=True,
            text=True,
        )

    def test_blocks_malformed_changeset_even_without_calculation_changes(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            base = self._init_repo(root)
            (root / ".changeset" / "multi-policy-recurring-streams.md").write_text(
                "---\nbump: minor\n---\n\nDocs-only malformed changeset.\n"
            )
            self._git(root, "add", ".")
            self._git(root, "commit", "-m", "malformed changeset")
            proc = self._run_script(root, base)
            self.assertNotEqual(proc.returncode, 0)
            combined = proc.stdout + proc.stderr
            self.assertIn("multi-policy-recurring-streams.md", combined)
            self.assertIn("bump", combined)

    def test_allows_valid_changeset_and_deleted_consumed_changeset(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            base = self._init_repo(root)
            (root / ".changeset" / "existing.md").unlink()
            (root / ".changeset" / "valid-change.md").write_text(
                '---\n"planfi-cli": minor\n---\n\nValid change.\n'
            )
            self._git(root, "add", "-A")
            self._git(root, "commit", "-m", "valid update")
            proc = self._run_script(root, base)
            self.assertEqual(proc.returncode, 0, proc.stderr + proc.stdout)

    def test_requires_calculation_impact_for_calculation_go_changes(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            base = self._init_repo(root)
            (root / "internal" / "budget").mkdir(parents=True)
            (root / "internal" / "budget" / "calc.go").write_text("package budget\n")
            (root / ".changeset" / "calc-change.md").write_text(
                '---\n"planfi-cli": minor\n---\n\nMissing impact paragraph.\n'
            )
            self._git(root, "add", ".")
            self._git(root, "commit", "-m", "calc without impact")
            proc = self._run_script(root, base)
            self.assertNotEqual(proc.returncode, 0)
            self.assertIn("Calculation impact:", proc.stderr + proc.stdout)

            (root / ".changeset" / "calc-change.md").write_text(
                '---\n"planfi-cli": minor\n---\n\nSummary.\n\nCalculation impact: Unchanged.\n'
            )
            self._git(root, "add", ".")
            self._git(root, "commit", "-m", "add impact")
            proc2 = self._run_script(root, base)
            self.assertEqual(proc2.returncode, 0, proc2.stderr + proc2.stdout)


if __name__ == "__main__":
    unittest.main()
