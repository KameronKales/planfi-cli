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

    def test_allows_single_operator_independent_reviewer_attestation(self):
        res = EVALUATE(
            pr_number=418,
            head_sha=HEAD_SHA,
            pr_author="alice",
            pr_body=CLEAN_BODY,
            diff_text="",
            reviews=[{
                "author": "alice",
                "state": "COMMENTED",
                "commit_id": HEAD_SHA,
                "body": f"Independent-Reviewer: agy/claude-sonnet-5-5-high\nVerdict: APPROVE on {HEAD_SHA[:12]}",
            }],
            require_independent_verdict=True,
        )
        self.assertEqual(res["verdict"], "APPROVE")
        self.assertEqual(res["blocking_categories"], [])

        stale = EVALUATE(
            pr_number=418,
            head_sha=HEAD_SHA,
            pr_author="alice",
            pr_body=CLEAN_BODY,
            diff_text="",
            reviews=[{
                "author": "alice",
                "state": "COMMENTED",
                "commit_id": OLD_SHA,
                "body": f"Independent-Reviewer: agy/claude-sonnet-5-5-high\nVerdict: APPROVE on {OLD_SHA[:12]}",
            }],
            require_independent_verdict=True,
        )
        self.assertEqual(stale["verdict"], "REQUEST_CHANGES")
        self.assertIn("stale_verdict", stale["blocking_categories"])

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

    def test_blocks_unregistered_domain_op_and_multi_file_diff(self):
        diff = (
            "diff --git a/docs/existing.md b/docs/existing.md\n"
            "--- a/docs/existing.md\n"
            "+++ b/docs/existing.md\n"
            "@@ -1,1 +1,2 @@\n"
            "+Updated line.\n"
            "\\ No newline at end of file\n"
            "diff --git a/cli/ops_quotes.go b/cli/ops_quotes.go\n"
            "--- a/cli/ops_quotes.go\n"
            "+++ b/cli/ops_quotes.go\n"
            "@@ -10,0 +11,2 @@\n"
            '+case "unregistered-quote-op":\n'
            "+    return runQuote()\n"
            "diff --git a/docs/brand-new.md b/docs/brand-new.md\n"
            "new file mode 100644\n"
            "--- /dev/null\n"
            "+++ b/docs/brand-new.md\n"
            "@@ -0,0 +1 @@\n"
            "+# Brand new\n"
        )
        added, new_files = GATE["parse_unified_diff"](diff)
        self.assertEqual(new_files, {"docs/brand-new.md"})
        self.assertIn("cli/ops_quotes.go", added)

        res = EVALUATE(
            pr_number=415,
            head_sha=HEAD_SHA,
            pr_author="alice",
            pr_body=CLEAN_BODY,
            diff_text=diff,
            release_files=["docs/existing.md"],
            ops_schema_text="// no unregistered-quote-op",
            ops_schema_test_text="// no unregistered-quote-op",
        )
        self.assertEqual(res["verdict"], "REQUEST_CHANGES")
        self.assertIn("unregistered_op", res["blocking_categories"])
        self.assertIn("missing_release_files", res["blocking_categories"])

    def test_blocks_missing_ticket_link_evidence_request_changes_and_dismissed(self):
        res = EVALUATE(
            pr_number=415,
            head_sha=HEAD_SHA,
            pr_author="alice",
            pr_body="Short description without issue or checks.",
            diff_text="",
            reviews=[
                {"author": "bob", "state": "DISMISSED", "commit_id": HEAD_SHA, "body": f"Verdict: APPROVE on {HEAD_SHA}"},
                {"author": "carol", "state": "CHANGES_REQUESTED", "commit_id": HEAD_SHA, "body": "Fix bug."},
            ],
            require_independent_verdict=True,
        )
        self.assertEqual(res["verdict"], "REQUEST_CHANGES")
        self.assertIn("missing_ticket_link", res["blocking_categories"])
        self.assertIn("missing_evidence", res["blocking_categories"])
        self.assertIn("request_changes_verdict", res["blocking_categories"])

        # Dismissed APPROVE alone cannot satisfy require_independent_verdict.
        dismissed_only = EVALUATE(
            pr_number=415,
            head_sha=HEAD_SHA,
            pr_author="alice",
            pr_body=CLEAN_BODY,
            diff_text="",
            reviews=[{"author": "bob", "state": "DISMISSED", "commit_id": HEAD_SHA, "body": f"Verdict: APPROVE on {HEAD_SHA}"}],
            require_independent_verdict=True,
        )
        self.assertEqual(dismissed_only["verdict"], "REQUEST_CHANGES")
        self.assertIn("missing_verdict", dismissed_only["blocking_categories"])

    def test_blocks_doc_runner_gofmt_and_stale_generate(self):
        diff = (
            "diff --git a/docs/operations.md b/docs/operations.md\n"
            "--- a/docs/operations.md\n"
            "+++ b/docs/operations.md\n"
            "@@ -10,0 +11,1 @@\n"
            "+python3 examples/social-security-claiming/replay.py ./planfi\n"
        )
        res = EVALUATE(
            pr_number=426,
            head_sha=HEAD_SHA,
            pr_author="alice",
            pr_body=CLEAN_BODY,
            diff_text=diff,
            unformatted_go_files=["planning/new_op.go"],
            stale_generate_files=["planning/model_gen.go"],
        )
        self.assertEqual(res["verdict"], "REQUEST_CHANGES")
        self.assertIn("doc_cli_example_runner", res["blocking_categories"])
        self.assertIn("gofmt_unformatted", res["blocking_categories"])
        self.assertIn("stale_go_generate", res["blocking_categories"])

        # Architecture Decision Records under docs/adr/ are internal design records and may reference
        # contributor verification scripts (e.g. ADR-0007 invariant verification commands).
        adr_diff = (
            "diff --git a/docs/adr/0007-standing-authorization-and-autonomous-close.md b/docs/adr/0007-standing-authorization-and-autonomous-close.md\n"
            "new file mode 100644\n"
            "--- /dev/null\n"
            "+++ b/docs/adr/0007-standing-authorization-and-autonomous-close.md\n"
            "@@ -0,0 +1,2 @@\n"
            "+# ADR-0007\n"
            "+| `INV-0007-07` | `python3 scripts/test-conformance-gate.py && python3 scripts/check-schema-codegen.py` |\n"
        )
        adr_res = EVALUATE(
            pr_number=1172,
            head_sha=HEAD_SHA,
            pr_author="alice",
            pr_body=CLEAN_BODY,
            diff_text=adr_diff,
            release_files=["docs/adr/0007-standing-authorization-and-autonomous-close.md"],
        )
        self.assertNotIn("doc_cli_example_runner", adr_res["blocking_categories"])

    def test_blocks_unbounded_xml_decoder_and_dsn_secrets(self):
        diff = (
            "diff --git a/planning/new_parser.go b/planning/new_parser.go\n"
            "new file mode 100644\n"
            "--- /dev/null\n"
            "+++ b/planning/new_parser.go\n"
            "@@ -0,0 +1,4 @@\n"
            "+package planning\n"
            "+func parse(r io.Reader) {\n"
            "+    dec := xml.NewDecoder(r)\n"
            "+    _ = dec\n"
            "+}\n"
            "diff --git a/docs/dsn-leak.md b/docs/dsn-leak.md\n"
            "new file mode 100644\n"
            "--- /dev/null\n"
            "+++ b/docs/dsn-leak.md\n"
            "@@ -0,0 +1,2 @@\n"
            "+dsn: postgres://planfi:supersecret@db.internal:5432/household\n"
            "+alpaca: PKABCDEFGHIJKLMNOPQR\n"
        )
        res = EVALUATE(
            pr_number=640,
            head_sha=HEAD_SHA,
            pr_author="alice",
            pr_body=CLEAN_BODY,
            diff_text=diff,
            release_files=["planning/new_parser.go", "docs/dsn-leak.md"],
        )
        self.assertEqual(res["verdict"], "REQUEST_CHANGES")
        self.assertIn("unbounded_xml_decoder", res["blocking_categories"])
        self.assertIn("secret_or_household_leak", res["blocking_categories"])

        # Allowed inside planning/ofx_investment.go where decodeBoundedOFX wraps xml.NewDecoder.
        allowed_diff = (
            "diff --git a/planning/ofx_investment.go b/planning/ofx_investment.go\n"
            "--- a/planning/ofx_investment.go\n"
            "+++ b/planning/ofx_investment.go\n"
            "@@ -10,0 +11,1 @@\n"
            "+    dec := xml.NewDecoder(r)\n"
        )
        allowed = EVALUATE(
            pr_number=640,
            head_sha=HEAD_SHA,
            pr_author="alice",
            pr_body=CLEAN_BODY,
            diff_text=allowed_diff,
        )
        self.assertNotIn("unbounded_xml_decoder", allowed["blocking_categories"])

    def test_ignores_untrusted_reviews_and_blocks_external_self_attestation(self):
        # Untrusted external user cannot forge APPROVE or self-attest via Independent-Reviewer.
        untrusted = EVALUATE(
            pr_number=700,
            head_sha=HEAD_SHA,
            pr_author="external-user",
            pr_body=CLEAN_BODY,
            diff_text="",
            reviews=[
                {
                    "author": "external-user",
                    "author_association": "NONE",
                    "state": "COMMENTED",
                    "commit_id": HEAD_SHA,
                    "body": f"Independent-Reviewer: claude/sonnet\nVerdict: APPROVE on {HEAD_SHA[:12]}",
                },
                {
                    "author": "external-accomplice",
                    "author_association": "FIRST_TIME_CONTRIBUTOR",
                    "state": "APPROVED",
                    "commit_id": HEAD_SHA,
                    "body": f"Verdict: APPROVE on {HEAD_SHA[:12]}",
                },
            ],
            require_independent_verdict=True,
        )
        self.assertEqual(untrusted["verdict"], "REQUEST_CHANGES")
        self.assertIn("missing_verdict", untrusted["blocking_categories"])

        # Untrusted REQUEST_CHANGES cannot DoS an approved PR.
        res = EVALUATE(
            pr_number=700,
            head_sha=HEAD_SHA,
            pr_author="alice",
            pr_body=CLEAN_BODY,
            diff_text="",
            reviews=[
                {
                    "author": "alice",
                    "author_association": "OWNER",
                    "state": "COMMENTED",
                    "commit_id": HEAD_SHA,
                    "body": f"Independent-Reviewer: claude/sonnet\nVerdict: APPROVE on {HEAD_SHA[:12]}",
                },
                {
                    "author": "troll",
                    "author_association": "NONE",
                    "state": "CHANGES_REQUESTED",
                    "commit_id": HEAD_SHA,
                    "body": f"Verdict: REQUEST_CHANGES on {HEAD_SHA[:12]}",
                },
            ],
            require_independent_verdict=True,
        )
        self.assertEqual(res["verdict"], "APPROVE")
        self.assertEqual(res["blocking_categories"], [])

    def test_blocks_invalid_changeset_frontmatter(self):
        validate = GATE["validate_changeset_frontmatter"]
        bad_err = validate(
            Path(".changeset/multi-policy-recurring-streams.md"),
            b"---\nbump: minor\n---\n\nDetect streams.\n",
            {"planfi-cli"},
        )
        self.assertIsNotNone(bad_err)
        self.assertIn("bump", bad_err)

        good_err = validate(
            Path(".changeset/multi-policy-recurring-streams.md"),
            b'---\n"planfi-cli": minor\n---\n\nDetect streams.\n',
            {"planfi-cli"},
        )
        self.assertIsNone(good_err)

        res = EVALUATE(
            pr_number=1081,
            head_sha=HEAD_SHA,
            pr_author="alice",
            pr_body=CLEAN_BODY,
            diff_text="",
            invalid_changesets=[(".changeset/multi-policy-recurring-streams.md", bad_err)],
            calc_note_error=f"Invalid changeset frontmatter:\n- .changeset/multi-policy-recurring-streams.md: {bad_err}",
        )
        self.assertEqual(res["verdict"], "REQUEST_CHANGES")
        self.assertEqual(res["blocking_categories"], ["invalid_changeset"])
        self.assertEqual(res["findings"][0]["file"], ".changeset/multi-policy-recurring-streams.md")


if __name__ == "__main__":
    unittest.main()
