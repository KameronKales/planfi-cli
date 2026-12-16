"""Rehearse the captain's read-only verification against recorded API shapes."""
import copy
import json
import os
import runpy
import subprocess
import tempfile
import yaml
from unittest.mock import patch
import unittest
from pathlib import Path

H1, H2 = "1" * 40, "2" * 40
REPO = "owner/planfi"
BRANCH = "changeset-release/main"
WORKFLOW = ".github/workflows/contributor-checks.yml"
ROOT = Path(__file__).resolve().parents[1]
JOBS = yaml.safe_load((ROOT / WORKFLOW).read_text())["jobs"]
VERIFY = Path(__file__).with_name("verify-rc-evidence.py")


class EvidenceTests(unittest.TestCase):
    def setUp(self):
        self.script = runpy.run_path(str(VERIFY))
        self.pr = {"number": 17, "state": "open",
                   "head": {"ref": BRANCH, "sha": H1, "repo": {"full_name": REPO}},
                   "base": {"ref": "main", "sha": "a" * 40, "repo": {"full_name": REPO}}}
        self.run = {"id": 42, "run_attempt": 1, "workflow_id": 99, "path": WORKFLOW,
                    "display_title": f"RC evidence for PR #17 at {H1}", "head_sha": H1,
                    "event": "workflow_dispatch", "head_branch": BRANCH,
                    "repository": {"full_name": REPO}, "head_repository": {"full_name": REPO},
                    "html_url": f"https://github.com/{REPO}/actions/runs/42",
                    "status": "completed", "conclusion": "success"}
        self.jobs = []
        for name, job in JOBS.items():
            steps = [step["name"] for step in job["steps"] if "name" in step]
            self.jobs.append({"name": name, "run_attempt": 1, "head_sha": H1, "status": "completed",
                              "conclusion": "success", "steps": [
                                  {"name": s, "status": "completed", "conclusion": "success"} for s in steps]})
        self.artifacts = [{"name": f"{name}-1", "expired": False, "size_in_bytes": 200}
                          for name in ("planning-conformance", "schema-compatibility")]

        self.runs = [self.run]
        self.attempts = {1: self.jobs}
        self.final_pr = self.pr
        self.reads = 0

    def verify(self):
        def api(path):
            if path == "pulls/17":
                self.reads += 1
                return self.pr if self.reads == 1 else self.final_pr
            if path == "actions/workflows/contributor-checks.yml":
                return {"id": 99, "path": WORKFLOW}
            if path.startswith("actions/workflows/99/runs?"):
                return {"workflow_runs": self.runs}
            if path.startswith("actions/runs/42/attempts/"):
                attempt = int(path.split("/")[4])
                return {"jobs": self.attempts[attempt]}
            if path.startswith("actions/runs/42/artifacts?"):
                return {"artifacts": self.artifacts}
            self.fail(path)
        return self.script["verify"](REPO, 17, api)

    def test_new_head_requires_new_evidence(self):
        self.verify()
        self.pr["head"]["sha"] = H2
        with self.assertRaisesRegex(ValueError, "SHA|head|dispatch"):
            self.verify()

    def test_approval_required_zero_jobs(self):
        self.jobs.clear()
        self.run["conclusion"] = "action_required"
        with self.assertRaisesRegex(ValueError, "action_required|missing"):
            self.verify()

    def test_hold_pending_cancelled_skipped_or_missing_gate(self):
        policy = next(job for job in self.jobs if job["name"] == "check-policy-release")
        archive = next(s for s in policy["steps"] if "archives" in s["name"])
        for status, conclusion in (("queued", None), ("completed", "cancelled"),
                                   ("completed", "skipped"), ("completed", "failure")):
            with self.subTest(status=status, conclusion=conclusion):
                archive.update(status=status, conclusion=conclusion)
                with self.assertRaisesRegex(ValueError, "archives"):
                    self.verify()
        policy["steps"].remove(archive)
        with self.assertRaisesRegex(ValueError, "archives"):
            self.verify()

    def test_sdk_e2e_gate_required(self):
        conformance = next(job for job in self.jobs if job["name"] == "check-conformance")
        sdk_step = next(s for s in conformance["steps"] if s["name"] == "Run TypeScript and Python SDK end-to-end tests")
        sdk_step.update(status="completed", conclusion="failure")
        with self.assertRaisesRegex(ValueError, "SDK end-to-end"):
            self.verify()
        conformance["steps"].remove(sdk_step)
        with self.assertRaisesRegex(ValueError, "SDK end-to-end"):
            self.verify()

    def test_upgrade_corpus_gate_required(self):
        race = next(job for job in self.jobs if job["name"] == "check-go-race")
        corpus_step = next(s for s in race["steps"] if s["name"] == "Verify golden SQLite upgrade and receipt replay corpus")
        corpus_step.update(status="completed", conclusion="failure")
        with self.assertRaisesRegex(ValueError, "golden SQLite upgrade"):
            self.verify()
        race["steps"].remove(corpus_step)
        with self.assertRaisesRegex(ValueError, "golden SQLite upgrade"):
            self.verify()

    def test_latest_attempt_must_stand_alone(self):
        self.run.update(run_attempt=2, conclusion="failure")
        self.attempts[2] = []
        with self.assertRaisesRegex(ValueError, "attempts/2.*missing"):
            self.verify()
        self.run["conclusion"] = "success"
        self.attempts[2] = self.jobs
        with self.assertRaisesRegex(ValueError, "another attempt"):
            self.verify()

    def test_missing_and_expired_reports(self):
        self.artifacts[0]["expired"] = True
        with self.assertRaisesRegex(ValueError, "planning-conformance"):
            self.verify()
        self.artifacts[0]["expired"] = False
        self.artifacts.pop()
        with self.assertRaisesRegex(ValueError, "schema-compatibility"):
            self.verify()

    def test_wrong_run_identity(self):
        for key, value in (("path", "other.yml"), ("workflow_id", 9), ("event", "pull_request"),
                           ("head_branch", "main"), ("display_title", "RC evidence for PR #18"),
                           ("head_repository", {"full_name": "fork/planfi"})):
            with self.subTest(key=key):
                self.runs = [dict(self.run, **{key: value})]
                with self.assertRaises(ValueError):
                    self.verify()

    def test_replacement_and_recovery(self):
        self.final_pr = copy.deepcopy(self.pr)
        self.final_pr["head"]["sha"] = H2
        with self.assertRaisesRegex(ValueError, "head moved"):
            self.verify()
        self.pr = self.final_pr
        self.runs = []
        with self.assertRaisesRegex(ValueError, "missing candidate dispatch"):
            self.verify()
        self.run.update(head_sha=H2, display_title=f"RC evidence for PR #17 at {H2}")
        for job in self.jobs:
            job["head_sha"] = H2
        self.runs = [self.run]
        self.assertIn(H2, self.verify())

    def test_dispatch_preflight(self):
        step = JOBS["candidate"]["steps"][0]["run"]
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            gh = work / "gh"
            gh.write_text('#!/bin/sh\ncat "$METADATA"\n')
            gh.chmod(0o755)
            metadata = work / "pr.json"
            metadata.write_text(json.dumps(self.pr))
            env = dict(os.environ, METADATA=str(metadata), PATH=directory + os.pathsep + os.environ["PATH"],
                       PR="17", EXPECTED_SHA=H1, GITHUB_SHA=H1, GITHUB_REPOSITORY=REPO,
                       GITHUB_REF="refs/heads/" + BRANCH, GITHUB_OUTPUT=str(work / "outputs"),
                       GITHUB_STEP_SUMMARY=str(work / "summary"))
            def preflight(**overrides):
                return subprocess.run(["bash", "-eo", "pipefail", "-c", step],
                                      env=dict(env, **overrides), capture_output=True).returncode
            self.assertEqual(preflight(), 0)
            self.assertIn("base=" + self.pr["base"]["sha"], (work / "outputs").read_text())
            for bad in (dict(PR="18"), dict(PR="0"), dict(EXPECTED_SHA="short"),
                        dict(GITHUB_REF="refs/heads/main"), dict(GITHUB_SHA=H2),
                        dict(EXPECTED_SHA=H2, GITHUB_SHA=H2)):
                with self.subTest(bad=bad):
                    self.assertNotEqual(preflight(**bad), 0)
            self.pr["head"]["repo"]["full_name"] = "fork/planfi"
            metadata.write_text(json.dumps(self.pr))
            self.assertNotEqual(preflight(), 0)
            metadata.unlink()
            self.assertNotEqual(preflight(), 0)

    def test_schema_compatibility_breaks(self):
        compare = runpy.run_path(str(VERIFY.with_name("check-rc-schemas.py")))["compare"]
        old = {"properties": {"amount": {"type": "string"}, "kind": {"enum": ["a", "b"]}}}
        for change in ({"required": ["amount"]}, {"properties": {}},
                       {"properties": {"amount": {"type": "number"}, "kind": {"enum": ["a", "b"]}}},
                       {"properties": {"amount": {"type": "string"}, "kind": {"enum": ["a"]}}}):
            changes = []
            compare(old, dict(old, **change), "op/requestSchema", True, changes)
            self.assertTrue(any(row["review_required"] for row in changes), change)

    def test_optional_const_and_boolean_enum(self):
        compare = runpy.run_path(str(VERIFY.with_name("check-rc-schemas.py")))["compare"]
        for old, new in (({"type": "string"}, {"type": "string", "const": None}),
                         ({"enum": [True]}, {"enum": [1]})):
            changes = []
            compare({"properties": {"optional": old}}, {"properties": {"optional": new}},
                    "op/requestSchema", True, changes)
            self.assertTrue(any(row["review_required"] for row in changes))

    def test_compact_only_change_and_broken_reference(self):
        module = runpy.run_path(str(VERIFY.with_name("check-rc-schemas.py")))
        doc = {"$schema": module["DRAFT"], "type": "string"}
        def run(extra):
            def read(binary, db, *args):
                if args == ("catalog",):
                    return [{"name": "fixture"}]
                if args == ("schema", "plan"):
                    return doc
                if "-result" in args:
                    return dict(doc, **{"$id": "urn:planfi:schema:fixture:result"})
                request = dict(doc)
                if binary == "candidate" and "-compact" in args:
                    request.update(extra)
                return {"requestSchema": request, "resultSchema": doc, "exampleRequest": "a"}
            report = {"changes": []}
            samples = {"fixture": [{"request": "a", "result": "b"}]}
            with patch.dict(module["check"].__globals__, read=read):
                module["check"]("baseline", "candidate", None, samples, report)
            return report["changes"]
        changes = run({"maxLength": 2})
        self.assertEqual([row["path"] for row in changes if row["review_required"]],
                         ["fixture/compact/requestSchema"])
        with self.assertRaisesRegex(ValueError, "missing"):
            run({"$ref": "urn:planfi:schema:missing"})


class SchemaGateTests(unittest.TestCase):
    def check(self, old_request, new_request, old_result=None, new_result=None,
              *, sample_result=None, standalone=None, added=False, old_plan=None, new_plan=None):
        module = runpy.run_path(str(VERIFY.with_name("check-rc-schemas.py")))
        draft = {"$schema": module["DRAFT"]}
        operation = "fixture"

        def read(binary, db, *args):
            if args == ("catalog",):
                names = ["existing"] if added else []
                if not added or binary == "candidate":
                    names.append(operation)
                return [{"name": name} for name in names]
            if args == ("schema", "plan"):
                return {**draft, **((new_plan if binary == "candidate" else old_plan) or {})}
            if args[-1] == "existing":
                if "-result" in args:
                    return {**draft, "$id": "urn:planfi:schema:existing:result"}
                return {"requestSchema": draft, "resultSchema": draft, "exampleRequest": {}}
            candidate = binary == "candidate"
            result = (new_result if candidate else old_result) or {}
            if "-result" in args:
                return {**draft, "$id": f"urn:planfi:schema:{operation}:result",
                        **(standalone if candidate and standalone is not None else result)}
            return {"requestSchema": {**draft, **(new_request if candidate else old_request)},
                    "resultSchema": {**draft, **result}, "exampleRequest": {}}

        report = {"changes": []}
        samples = {operation: [{"request": {}, "result": sample_result}]}
        if added:
            samples["existing"] = [{"request": {}, "result": None}]
        with patch.dict(module["check"].__globals__, read=read):
            module["check"]("baseline", "candidate", None, samples, report)
        return {row["path"] for row in report["changes"] if row["review_required"]}

    def test_replay_row_representation(self):
        module = runpy.run_path(str(VERIFY.with_name("check-rc-schemas.py")))
        draft = {"$schema": module["DRAFT"]}
        name = "replay-forecast"
        uri = f"urn:planfi:schema:{name}:result"
        ref = {"$ref": uri + "#/items"}
        row = {"type": "object", "properties": {"cash": {"properties": {
            "currency": {"const": "USD"}, "amount": {"pattern": "^[0-9]+[.][0-9]{2}$"}}}}}
        sample = {"rows": [{"cash": {"currency": "USD", "amount": "0.00"}}], "scenario": "s"}

        def run(*, before=None, after=None, previous_row=row, candidate_row=row,
                previous_id=uri, extra_required=False):
            def read(binary, db, *args):
                candidate = binary == "candidate"
                if args == ("catalog",):
                    return [{"name": name}]
                if args == ("schema", "plan"):
                    return draft
                item = candidate_row if candidate else previous_row
                result = {**draft, "type": "array", "items": item}
                if "-result" in args:
                    return {**result, "$id": uri if candidate else previous_id}
                if "-compact" in args:
                    item = (after or ref) if candidate else (before or item)
                request = {**draft, "type": "object", "properties": {
                    "rows": {"type": "array", "items": item}}, "required": ["rows"]}
                if candidate and extra_required:
                    request["required"].append("scenario")
                return {"requestSchema": request, "resultSchema": result, "exampleRequest": sample}

            report = {"changes": []}
            with patch.dict(module["check"].__globals__, read=read):
                module["check"]("baseline", "candidate", None,
                                {name: [{"request": sample, "result": sample["rows"]}]}, report)
            return report["changes"]

        changes = run()
        self.assertEqual(len(changes), 1)
        self.assertFalse(changes[0]["review_required"])
        self.assertEqual(changes[0]["path"], name + "/compact/requestSchema/properties/rows/items")
        for target in ("urn:missing", uri + "#/missing"):
            with self.subTest(target=target), self.assertRaises(ValueError):
                run(after={"$ref": target})
        controls = [
            {"after": {"$ref": uri + "#/items/properties/cash"}},
            {"after": {**ref, "minProperties": 1}},
            {"extra_required": True},
            {"previous_id": "urn:wrong"},
        ]
        for field, constraint in (("currency", {"enum": ["USD", "EUR"]}),
                                  ("amount", {"pattern": "^[0-9]+[.][0-9]+$"})):
            changed = copy.deepcopy(row)
            changed["properties"]["cash"]["properties"][field] = constraint
            controls.extend([{"candidate_row": changed}, {"before": ref, "candidate_row": changed}])
        for scoped in ({"$ref": "#/$defs/cash", "$defs": {"cash": {}}},
                       {"$anchor": "cash"}, {"$id": "urn:scope"}):
            controls.append({"candidate_row": scoped, "previous_row": scoped})
        for kwargs in controls:
            with self.subTest(kwargs=kwargs):
                try:
                    changes = run(**kwargs)
                except ValueError:
                    continue
                self.assertTrue(any(item["review_required"] for item in changes))

    def test_new_optional_request_property(self):
        closed = {"type": "object", "additionalProperties": False}
        typed = {"type": "object", "additionalProperties": {"type": "integer"}}
        prop = {"limit": {"type": "string"}}
        self.assertFalse(self.check(closed, dict(closed, properties=prop)))
        self.assertTrue(self.check(typed, dict(typed, properties=prop)))

    def test_archived_account_results(self):
        account = {"type": "object", "additionalProperties": False,
                   "properties": {"id": {"type": "string"}}}
        archived = copy.deepcopy(account)
        archived["properties"]["archived"] = {"type": "boolean"}
        saved = {"account": {"id": "finch-former", "archived": True}}
        for listing in (False, True):
            def schema(item):
                record = {"properties": {"account": item}}
                if listing:
                    return {"properties": {"accounts": {"type": "array", "items": record}}}
                return record
            with self.subTest(listing=listing):
                holds = self.check({}, {}, schema(account), schema(archived),
                                   sample_result={"accounts": [saved]} if listing else saved)
                self.assertEqual(len(holds), 3)
                self.assertTrue(all(path.endswith("/properties/archived") for path in holds))

    def test_enum_direction(self):
        def optional(*values):
            return {"properties": {"kind": {"enum": list(values)}}}
        old, new = optional("income", "expense"), optional("income", "expense", "transfer")
        self.assertFalse(self.check(old, new))
        self.assertTrue(self.check(new, old))
        self.assertTrue(self.check({}, {}, old, new, sample_result={"kind": "transfer"}))

    def test_request_enum_referenced_under_not(self):
        from jsonschema import Draft202012Validator

        for ref in ({"$ref": "#/properties/kind"}, {"$dynamicRef": "#kind"}):
            with self.subTest(ref=ref):
                old = {"type": "object", "properties": {
                    "kind": {"$dynamicAnchor": "kind", "enum": ["income"]},
                    "excludedKind": {"not": ref},
                }}
                new = copy.deepcopy(old)
                new["properties"]["kind"]["enum"].append("expense")
                instance = {"excludedKind": "expense"}
                self.assertTrue(Draft202012Validator(old).is_valid(instance))
                self.assertFalse(Draft202012Validator(new).is_valid(instance))
                self.assertEqual(self.check(old, new), {
                    f"fixture/{mode}/requestSchema/properties/kind" for mode in ("full", "compact")
                })

    def test_shared_plan_referenced_under_not(self):
        request = {"properties": {"excludedKind": {"not": {
            "$ref": "urn:planfi:schema:plan#/properties/kind"
        }}}}
        old = {"properties": {"kind": {"enum": ["income"]}}}
        new = {"properties": {"kind": {"enum": ["income", "expense"]}}}
        self.assertEqual(self.check(request, request, old_plan=old, new_plan=new),
                         {"plan/properties/kind"})

    def test_schema_referenced_inside_annotation(self):
        old = {"examples": [{"enum": ["income", "expense"]}],
               "properties": {"kind": {"$ref": "#/examples/0"}}}
        new = dict(old, examples=[{"enum": ["income"]}])
        self.assertEqual(self.check(old, new), {
            f"fixture/{mode}/requestSchema/examples/0" for mode in ("full", "compact")
        })
        self.assertFalse(self.check({"examples": old["examples"]}, {"examples": new["examples"]}))

    def test_constraints_omitted_from_sample(self):
        for old, new in (
            ({"const": {"title": "before"}}, {"const": {"title": "after"}}),
            ({"not": {"enum": ["expense"]}}, {"not": {"enum": ["expense", "income"]}}),
            ({"oneOf": [{"enum": ["checking"]}, {"enum": ["savings"]}]},
             {"oneOf": [{"enum": ["checking"]}, {"enum": ["savings", "checking"]}]}),
        ):
            with self.subTest(old=old):
                self.assertTrue(self.check({"properties": {"optional": old}},
                                           {"properties": {"optional": new}}))

    def test_reference_targets_omitted_from_sample(self):
        for ref, extra in (
            ({"$dynamicRef": "#missing"}, {}),
            ({"$ref": "#/title"}, {"title": "Example"}),
            ({"$ref": "#/extension"}, {"extension": {"$ref": "#missing"}}),
        ):
            with self.subTest(ref=ref), self.assertRaises(ValueError):
                self.check({}, {**extra, "properties": {"optional": ref}})

    def test_recursive_schema(self):
        recursive = {"properties": {"next": {"$ref": "#"}}}
        self.assertFalse(self.check(recursive, recursive))

    def test_live_result_against_new_standalone_document(self):
        with self.assertRaisesRegex(ValueError, "integer"):
            self.check({}, {}, new_result={"type": "string"}, standalone={"type": "integer"},
                       sample_result="live", added=True)

    def test_exact_decimal_share_precision(self):
        module = runpy.run_path(str(VERIFY.with_name("check-rc-schemas.py")))
        load_json = module["load_json"]
        request_schema = load_json(json.dumps({
            "$schema": module["DRAFT"],
            "type": "object",
            "properties": {
                "trade": {
                    "type": "object",
                    "properties": {
                        "shares": {"type": "number", "exclusiveMinimum": 0, "multipleOf": 0.000001},
                    },
                    "required": ["shares"],
                },
                "count": {"type": "integer"},
            },
        }))
        result_schema = load_json(json.dumps({
            "$schema": module["DRAFT"],
            "$id": "urn:planfi:schema:post-brokerage-trade:result",
            "type": "object",
            "properties": {
                "shares": {"type": "number", "exclusiveMinimum": 0, "multipleOf": 0.000001},
            },
        }))
        plan_schema = load_json(json.dumps({"$schema": module["DRAFT"]}))

        def run_with_sample(sample_line):
            def read(binary, db, *args):
                if args == ("catalog",):
                    return [{"name": "post-brokerage-trade"}]
                if args == ("schema", "plan"):
                    return plan_schema
                if "-result" in args:
                    return result_schema
                return {
                    "requestSchema": request_schema,
                    "resultSchema": result_schema,
                    "exampleRequest": load_json('{"trade": {"shares": 0.1}, "count": 1.0}'),
                }

            with tempfile.TemporaryDirectory() as directory:
                samples_file = Path(directory) / "samples.jsonl"
                samples_file.write_text(sample_line + "\n")
                samples = module["load_samples"](samples_file)
            report = {"changes": []}
            with patch.dict(module["check"].__globals__, read=read):
                module["check"]("baseline", "candidate", None, samples, report)
            return report

        valid_line = '{"operation": "post-brokerage-trade", "request": {"trade": {"shares": 0.1}, "count": 1e6}, "result": {"shares": 0.1}}'
        report = run_with_sample(valid_line)
        self.assertEqual(report["changes"], [])

        overprecise_line = '{"operation": "post-brokerage-trade", "request": {"trade": {"shares": 0.25000000000000001}}, "result": {"shares": 0.25}}'
        with self.assertRaisesRegex(ValueError, "multiple of 0.000001"):
            run_with_sample(overprecise_line)

        # Decimal schema limit changes must serialize cleanly in diff reports.
        changes = []
        module["compare"](
            load_json('{"multipleOf": 0.000001}'),
            load_json('{"multipleOf": 0.0001}'),
            "post-brokerage-trade/full/requestSchema/properties/shares",
            True,
            changes,
        )
        self.assertEqual(len(changes), 1)
        self.assertTrue(changes[0]["review_required"])
        self.assertIn("0.000001 -> 0.0001", changes[0]["change"])
        json.dumps(changes)


if __name__ == "__main__":
    unittest.main()
