"""Offline unit tests and negative-control suite for scripts/check-pr-review-gate.py."""
import json
from pathlib import Path
import runpy
import unittest

GATE = runpy.run_path(str(Path(__file__).with_name("check-pr-review-gate.py")))
EVALUATE = GATE["evaluate_pr"]
FORMAT_COMMENT = GATE["format_sticky_comment"]

HEAD_SHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
OLD_SHA = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
CLEAN_BODY = "Closes #406.\n\n### Verification\n- `go test ./...` PASS\n- Conformance PASS\n"


class PRReviewGateTests(unittest.TestCase):
    def test_clean_pr_approves(self):
        diff = (
            "diff --git a/docs/guide.md b/docs/guide.md\n"
            "new file mode 100644\n"
            "--- /dev/null\n"
            "+++ b/docs/guide.md\n"
            "@@ -0,0 +1,2 @@\n"
            "+# Guide\n"
            "+Clean documentation.\n"
        )
        res = EVALUATE(
            pr_number=415,
            head_sha=HEAD_SHA,
            pr_author="alice",
            pr_body=CLEAN_BODY,
            diff_text=diff,
            release_files=["docs/guide.md"],
            reviews=[{"author": "bob", "state": "COMMENTED", "body": f"Verdict: APPROVE on {HEAD_SHA[:12]}"}],
            require_independent_verdict=True,
            is_first_commit=True,
        )
        self.assertEqual(res["verdict"], "APPROVE")
        self.assertEqual(res["blocking_categories"], [])
        self.assertTrue(res["is_first_commit"])
        json.dumps(res)
        self.assertIn("<!-- planfi-pr-review-gate -->", FORMAT_COMMENT(res))

    def test_blocks_missing_release_files_entry(self):
        diff = (
            "diff --git a/docs/new-guide.md b/docs/new-guide.md\n"
            "new file mode 100644\n"
            "--- /dev/null\n"
            "+++ b/docs/new-guide.md\n"
            "@@ -0,0 +1 @@\n"
            "+# New Guide\n"
        )
        res = EVALUATE(
            pr_number=415,
            head_sha=HEAD_SHA,
            pr_author="alice",
            pr_body=CLEAN_BODY,
            diff_text=diff,
            release_files=["README.md"],
        )
        self.assertEqual(res["verdict"], "REQUEST_CHANGES")
        self.assertIn("missing_release_files", res["blocking_categories"])

    def test_blocks_unregistered_cli_operation(self):
        diff = (
            "diff --git a/cli/ops.go b/cli/ops.go\n"
            "--- a/cli/ops.go\n"
            "+++ b/cli/ops.go\n"
            "@@ -100,0 +101,2 @@\n"
            '+case "new-unregistered-op":\n'
            "+    return runNewOp()\n"
        )
        res = EVALUATE(
            pr_number=415,
            head_sha=HEAD_SHA,
            pr_author="alice",
            pr_body=CLEAN_BODY,
            diff_text=diff,
            ops_schema_text='// existing ops only',
            ops_schema_test_text='// existing tests only',
        )
        self.assertEqual(res["verdict"], "REQUEST_CHANGES")
        self.assertIn("unregistered_op", res["blocking_categories"])

    def test_blocks_raw_float64_in_public_contract(self):
        diff = (
            "diff --git a/planning/new_contract.go b/planning/new_contract.go\n"
            "--- /dev/null\n"
            "+++ b/planning/new_contract.go\n"
            "@@ -0,0 +1,4 @@\n"
            "+package planning\n"
            "+type BadContract struct {\n"
            "+    Amount float64 `json:\"amount\"`\n"
            "+}\n"
        )
        res = EVALUATE(
            pr_number=415,
            head_sha=HEAD_SHA,
            pr_author="alice",
            pr_body=CLEAN_BODY,
            diff_text=diff,
            release_files=["planning/new_contract.go"],
        )
        self.assertEqual(res["verdict"], "REQUEST_CHANGES")
        self.assertIn("float64_contract", res["blocking_categories"])

    def test_blocks_stale_reviewer_verdict(self):
        res = EVALUATE(
            pr_number=415,
            head_sha=HEAD_SHA,
            pr_author="alice",
            pr_body=CLEAN_BODY,
            diff_text="",
            reviews=[{"author": "bob", "state": "COMMENTED", "body": f"Verdict: APPROVE on {OLD_SHA[:12]}"}],
            require_independent_verdict=True,
        )
        self.assertEqual(res["verdict"], "REQUEST_CHANGES")
        self.assertIn("stale_verdict", res["blocking_categories"])

    def test_blocks_self_approval(self):
        res = EVALUATE(
            pr_number=415,
            head_sha=HEAD_SHA,
            pr_author="alice",
            pr_body=CLEAN_BODY,
            diff_text="",
            reviews=[{"author": "alice", "state": "APPROVED", "commit_id": HEAD_SHA, "body": f"Verdict: APPROVE on {HEAD_SHA}"}],
            require_independent_verdict=True,
        )
        self.assertEqual(res["verdict"], "REQUEST_CHANGES")
        self.assertIn("self_approval", res["blocking_categories"])

    def test_blocks_secret_and_missing_changeset(self):
        diff = (
            "diff --git a/docs/leak.md b/docs/leak.md\n"
            "--- /dev/null\n"
            "+++ b/docs/leak.md\n"
            "@@ -0,0 +1 @@\n"
            "+token: ghp_1234567890abcdef1234\n"
        )
        res = EVALUATE(
            pr_number=415,
            head_sha=HEAD_SHA,
            pr_author="alice",
            pr_body=CLEAN_BODY,
            diff_text=diff,
            release_files=["docs/leak.md"],
            calc_note_error="missing Calculation impact note",
        )
        self.assertEqual(res["verdict"], "REQUEST_CHANGES")
        self.assertIn("secret_or_household_leak", res["blocking_categories"])
        self.assertIn("missing_changeset", res["blocking_categories"])


if __name__ == "__main__":
    unittest.main()
