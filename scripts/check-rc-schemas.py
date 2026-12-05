"""Compare the public v1 operations of two binaries and validate the candidate schemas."""
import argparse
from importlib.metadata import version
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

DRAFT = "https://json-schema.org/draft/2020-12/schema"


def same_json(left, right):
    # Python booleans compare equal to integers, including inside containers.
    return left == right and json.dumps(left, sort_keys=True) == json.dumps(right, sort_keys=True)


def compare(old, new, path, request, changes):
    """Record additions and conservatively hold changed constraints for review."""
    if same_json(old, new):
        return

    def record(detail, breaking=True):
        changes.append({"path": path, "change": detail, "review_required": breaking})

    if not isinstance(old, dict) or not isinstance(new, dict):
        record(f"{old} -> {new}")
        return
    for key in sorted(old.keys() | new.keys()):
        before, after = old.get(key), new.get(key)
        if (key in old and key in new and same_json(before, after)) or key in ("description", "title", "examples", "$comment"):
            continue
        location = f"{path}/{key}"
        if key in ("properties", "$defs"):
            left, right = before or {}, after or {}
            for name in sorted(left.keys() | right.keys()):
                if name not in left or name not in right:
                    removed = name not in right
                    changes.append({"path": f"{location}/{name}", "change": "removed" if removed else "added",
                                    "review_required": removed})
                else:
                    compare(left[name], right[name], f"{location}/{name}", request, changes)
        elif key == "required":
            added = sorted(set(after or []) - set(before or []))
            removed = sorted(set(before or []) - set(after or []))
            record(f"required added {added}, removed {removed}", bool(added if request else removed))
        elif key == "enum":
            narrowed = after is not None and (before is None or any(not any(same_json(v, w) for w in after) for v in before))
            record(f"enum {before} -> {after}", narrowed)
        elif key in ("oneOf", "anyOf", "allOf", "prefixItems") and before and after and len(before) == len(after):
            for i, (left, right) in enumerate(zip(before, after)):
                compare(left, right, f"{location}/{i}", request, changes)
        elif isinstance(before, dict) and isinstance(after, dict):
            compare(before, after, location, request, changes)
        else:
            left = json.dumps(before) if key in old else "(absent)"
            right = json.dumps(after) if key in new else "(absent)"
            record(f"{key}: {left} -> {right}")


def read(binary, db, *args):
    raw = subprocess.check_output([binary, "--db", db, "--json", "ops", *args])
    reply = json.loads(raw)
    if reply["apiVersion"] != 1 or reply["ok"] is not True:
        raise ValueError(f"{binary} ops {args} did not return v1 success")
    return reply["result"]


def catalog(binary, db):
    names = [op["name"] for op in read(binary, db, "catalog")]
    if not names or len(names) != len(set(names)):
        raise ValueError(f"invalid catalog from {binary}")
    return set(names)


def check(previous, candidate, db, samples, report):
    from jsonschema import Draft202012Validator
    from referencing import Registry
    from referencing.jsonschema import DRAFT202012

    def validate_document(doc, registry):
        if doc.get("$schema") != DRAFT:
            raise ValueError("missing Draft 2020-12 declaration")
        Draft202012Validator.check_schema(doc)
        root = DRAFT202012.create_resource(doc)

        def resolve(resource, resolver):
            if isinstance(resource.contents, dict) and "$ref" in resource.contents:
                resolver.lookup(resource.contents["$ref"])
            for child in resource.subresources():
                resolve(child, resolver.in_subresource(child))

        resolve(root, registry.resolver_with_root(root))

    old, new = catalog(previous, db), catalog(candidate, db)
    changes = report["changes"]
    report.update(operation_count=len(new), baseline_operation_count=len(old))
    for name in sorted(old ^ new):
        changes.append({"path": name, "change": "added" if name in new else "removed", "review_required": name in old})
    plan = read(candidate, db, "schema", "plan")
    plan_uri = "urn:planfi:schema:plan"
    registry = Registry().with_resource(plan_uri, DRAFT202012.create_resource(plan))
    validate_document(plan, registry)
    compare(read(previous, db, "schema", "plan"), plan, "plan", True, changes)
    if new != samples.keys():
        raise ValueError(f"live sample catalog mismatch: {sorted(new ^ samples.keys())}")
    for name in sorted(new):
        result = read(candidate, db, "schema", "-result", name)
        uri = f"urn:planfi:schema:{name}:result"
        if result["$id"] != uri:
            raise ValueError(f"{name} result has wrong $id")
        # Compact result references point to this operation's published document.
        resources = registry.with_resource(uri, DRAFT202012.create_resource(result))
        try:
            validate_document(result, resources)
            if name in old:
                compare(read(previous, db, "schema", "-result", name), result,
                        f"{name}/standaloneResult", False, changes)
            for mode in ([], ["-compact"]):
                spec = read(candidate, db, "schema", *mode, "-example", name)
                for key in ("requestSchema", "resultSchema"):
                    validate_document(spec[key], resources)
                request = Draft202012Validator(spec["requestSchema"], registry=resources)
                response = Draft202012Validator(spec["resultSchema"], registry=resources)
                request.validate(spec["exampleRequest"])
                for sample in samples[name]:
                    request.validate(sample["request"])
                    response.validate(sample["result"])
                if name in old:
                    mode_name = "compact" if mode else "full"
                    baseline = read(previous, db, "schema", *mode, name)
                    for key in ("requestSchema", "resultSchema"):
                        compare(baseline[key], spec[key], f"{name}/{mode_name}/{key}", key == "requestSchema", changes)
        except Exception as exc:
            raise ValueError(f"{name}: {exc}") from exc


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("previous", type=Path)
    parser.add_argument("candidate", type=Path)
    parser.add_argument("--baseline-tag", required=True)
    parser.add_argument("--baseline-sha", required=True)
    parser.add_argument("--candidate-sha", required=True)
    parser.add_argument("--samples", required=True, type=Path)
    parser.add_argument("--report", type=Path, required=True)
    args = parser.parse_args()
    report = dict(baseline_tag=args.baseline_tag, baseline_sha=args.baseline_sha, candidate_sha=args.candidate_sha,
                  binary_version=subprocess.check_output([args.candidate.resolve(), "version"], text=True).strip(),
                  validators={name: version(name) for name in ("jsonschema", "referencing")}, changes=[])
    try:
        samples = {}
        with args.samples.open() as stream:
            for line in stream:
                row = json.loads(line)
                samples.setdefault(row["operation"], []).append(row)
        with TemporaryDirectory() as work:
            check(args.previous.resolve(), args.candidate.resolve(), Path(work) / "synthetic.sqlite", samples, report)
    except Exception as exc:
        report["error"] = str(exc)
    args.report.write_text(json.dumps(report, indent=2) + "\n")
    breaking = [item for item in report["changes"] if item["review_required"]]
    for item in breaking:
        print(f"HOLD {item['path']}: {item['change']}")
    summary = (f"{report['baseline_tag']} ({report['baseline_sha']}) → {report['binary_version']} "
               f"({report['candidate_sha']}), {report.get('operation_count', 0)} operations. "
               f"Validators {report['validators']}. {len(report['changes'])} differences, {len(breaking)} require review.")
    print(summary)
    if "GITHUB_STEP_SUMMARY" in os.environ:
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a") as stream:
            print(summary, file=stream)
    if "error" in report:
        sys.exit(report["error"])
    return bool(breaking)


if __name__ == "__main__":
    sys.exit(main())
