"""Compare the public v1 operations of two binaries and validate the candidate schemas."""
import argparse
from copy import deepcopy
from decimal import Decimal
from fractions import Fraction
from importlib.metadata import version
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

DRAFT = "https://json-schema.org/draft/2020-12/schema"


def load_json(raw):
    # Preserve decimal precision for JSON numbers so schema limits and samples
    # are not rounded through binary IEEE 754 floats.
    return json.loads(raw, parse_float=Decimal)


def format_json(value):
    if isinstance(value, Decimal):
        return str(value)
    if isinstance(value, dict):
        items = ", ".join(f"{json.dumps(k)}: {format_json(v)}" for k, v in value.items())
        return "{" + items + "}"
    if isinstance(value, list):
        return "[" + ", ".join(format_json(v) for v in value) + "]"
    return json.dumps(value)


def same_json(left, right):
    # Python booleans compare equal to integers, including inside containers.
    if isinstance(left, bool) or isinstance(right, bool):
        return left is right
    if isinstance(left, dict) and isinstance(right, dict):
        return left.keys() == right.keys() and all(same_json(left[k], right[k]) for k in left)
    if isinstance(left, list) and isinstance(right, list):
        return len(left) == len(right) and all(same_json(a, b) for a, b in zip(left, right))
    return left == right


def added_property_needs_review(published, field, request):
    fallback = published.get("additionalProperties", True)
    if request:
        if field in (True, {}):
            return False
        # A pattern may have admitted the key without applying the fallback.
        if published.get("patternProperties"):
            return True
        return fallback is not False and not same_json(fallback, field)
    # A published consumer applies its unmatched-key constraints to the
    # candidate's new field. Hold unless it clearly accepts those values.
    if "additionalProperties" not in published and "unevaluatedProperties" in published:
        return True
    return fallback not in (True, {}) and not same_json(fallback, field)


def compare(old, new, path, request, changes):
    """Record additions and conservatively hold changed constraints for review."""
    if same_json(old, new):
        return

    def record(detail, breaking=True):
        changes.append({"path": path, "change": detail, "review_required": breaking})

    if not isinstance(old, dict) or not isinstance(new, dict):
        record(f"{format_json(old)} -> {format_json(new)}")
        return
    for key in sorted(old.keys() | new.keys()):
        before, after = old.get(key), new.get(key)
        if (key in old and key in new and same_json(before, after)) or key in ("description", "title", "examples", "$comment"):
            continue
        location = f"{path}/{key}"
        if key == "properties":
            left, right = before or {}, after or {}
            for name in sorted(left.keys() | right.keys()):
                if name not in left or name not in right:
                    removed = name not in right
                    hold = removed or added_property_needs_review(old, right[name], request)
                    changes.append({"path": f"{location}/{name}", "change": "removed" if removed else "added",
                                    "review_required": hold})
                else:
                    compare(left[name], right[name], f"{location}/{name}", request, changes)
        elif key == "required":
            added = sorted(set(after or []) - set(before or []))
            removed = sorted(set(before or []) - set(after or []))
            record(f"required added {added}, removed {removed}", bool(added if request else removed))
        elif key == "enum":
            narrowed = after is not None and (before is None or any(
                not any(same_json(value, other) for other in after) for value in before))
            widened = before is not None and (after is None or any(
                not any(same_json(value, other) for other in before) for value in after))
            record(f"enum {format_json(before)} -> {format_json(after)}", narrowed or (not request and widened))
        elif key in ("items", "additionalProperties") and isinstance(before, dict) and isinstance(after, dict):
            compare(before, after, location, request, changes)
        else:
            # const is literal JSON. Changes to a definition or a branch of
            # not, oneOf or a conditional require review in its use context.
            left = format_json(before) if key in old else "(absent)"
            right = format_json(after) if key in new else "(absent)"
            record(f"{key}: {left} -> {right}")


def expanded_replay_request(old, new, old_full, new_full, old_result, new_result):
    """Return a comparison copy only for the proven inline-to-/items move."""
    uri = "urn:planfi:schema:replay-forecast:result"
    reference = {"$ref": uri + "#/items"}

    def has_scope(node):
        if isinstance(node, dict):
            return any(key.startswith("$") or has_scope(value) for key, value in node.items())
        if isinstance(node, list):
            return any(has_scope(value) for value in node)
        return False

    items = []
    for doc in (old, old_full, new_full, new):
        if doc.get("$schema") != DRAFT or any(
                key.startswith("$") and key not in ("$schema", "$defs") for key in doc):
            return None
        rows = doc.get("properties", {}).get("rows")
        if not isinstance(rows, dict) or "items" not in rows or any(key.startswith("$") for key in rows):
            return None
        items.append(rows["items"])
    for doc in (old_result, new_result):
        if (doc.get("$schema") != DRAFT or doc.get("$id") != uri or "items" not in doc
                or any(key.startswith("$") and key not in ("$schema", "$id") for key in doc)):
            return None
    target = new_result["items"]
    if (not same_json(items[-1], reference) or not isinstance(target, dict) or has_scope(target)
            or not all(same_json(item, target) for item in [*items[:-1], old_result["items"]])):
        return None
    expanded = deepcopy(new)
    expanded["properties"]["rows"]["items"] = target
    return expanded


def changed_reference_targets(old, new, path, targets):
    """Find changed schemas reused elsewhere, including pointers into annotation data."""
    if same_json(old, new):
        return
    if id(new) in targets:
        yield path
    if isinstance(new, dict):
        for key, value in new.items():
            previous = old.get(key) if isinstance(old, dict) else None
            yield from changed_reference_targets(previous, value, f"{path}/{key}", targets)
    elif isinstance(new, list):
        for index, value in enumerate(new):
            previous = old[index] if isinstance(old, list) and index < len(old) else None
            yield from changed_reference_targets(previous, value, f"{path}/{index}", targets)


def read(binary, db, *args):
    raw = subprocess.check_output([binary, "--db", db, "--json", "ops", *args])
    reply = load_json(raw)
    if reply["apiVersion"] != 1 or reply["ok"] is not True:
        raise ValueError(f"{binary} ops {args} did not return v1 success")
    return reply["result"]


def load_samples(path):
    samples = {}
    with Path(path).open() as stream:
        for line in stream:
            row = load_json(line)
            samples.setdefault(row["operation"], []).append(row)
    return samples


def exact_validator_class():
    from jsonschema import Draft202012Validator, ValidationError
    from jsonschema.validators import extend

    def is_exact_integer(checker, instance):
        if isinstance(instance, bool):
            return False
        if isinstance(instance, int):
            return True
        if isinstance(instance, Decimal):
            if not instance.is_finite():
                return False
            _, digits, exp = instance.as_tuple()
            if exp >= 0:
                return True
            frac = digits[exp:] if -exp < len(digits) else digits
            return all(d == 0 for d in frac)
        return isinstance(instance, float) and instance.is_integer()

    def exact_multiple_of(validator, divisor, instance, schema):
        if not validator.is_type(instance, "number"):
            return
        if (Fraction(instance) / Fraction(divisor)).denominator != 1:
            yield ValidationError(f"{instance!r} is not a multiple of {divisor}")

    return extend(
        Draft202012Validator,
        validators={"multipleOf": exact_multiple_of},
        type_checker=Draft202012Validator.TYPE_CHECKER.redefine("integer", is_exact_integer),
    )


def catalog(binary, db):
    names = [op["name"] for op in read(binary, db, "catalog")]
    if not names or len(names) != len(set(names)):
        raise ValueError(f"invalid catalog from {binary}")
    return set(names)


def check(previous, candidate, db, samples, report):
    from referencing import Registry
    from referencing.jsonschema import DRAFT202012

    Validator = exact_validator_class()

    # Shared resources (the plan and standalone results) can be referenced by
    # other documents. Keep resolved nodes alive and compare after all lookups.
    reference_targets = {}
    comparisons = []
    comparison_copies = {}

    def queue_comparison(old, new, path, request):
        if not same_json(old, new):
            comparisons.append((old, new, path, request))

    def validate_document(doc, registry):
        if doc.get("$schema") != DRAFT:
            raise ValueError("missing Draft 2020-12 declaration")
        Validator.check_schema(doc)
        root = DRAFT202012.create_resource(doc)

        visited = set()

        def resolve(resource, resolver, *, reference_target=False):
            # A parsed JSON node has one location in its source document.
            # References (including cycles) revisit that same node.
            node = id(resource.contents)
            if node in visited:
                return
            visited.add(node)
            if reference_target:
                # A pointer can also land in annotation data outside the
                # subschemas already checked by the document's metaschema.
                Validator.check_schema(resource.contents)
            if isinstance(resource.contents, dict):
                for key in ("$ref", "$dynamicRef"):
                    if key in resource.contents:
                        target = resolver.lookup(resource.contents[key])
                        reference_targets[id(target.contents)] = target.contents
                        resolve(DRAFT202012.create_resource(target.contents), target.resolver,
                                reference_target=True)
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
    queue_comparison(read(previous, db, "schema", "plan"), plan, "plan", True)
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
            standalone = Validator(result, registry=resources)
            if not samples[name]:
                raise ValueError("missing live sample")
            for sample in samples[name]:
                standalone.validate(sample["result"])
            if name in old:
                previous_result = read(previous, db, "schema", "-result", name)
                queue_comparison(previous_result, result,
                                 f"{name}/standaloneResult", False)
            for mode in ([], ["-compact"]):
                spec = read(candidate, db, "schema", *mode, "-example", name)
                for key in ("requestSchema", "resultSchema"):
                    validate_document(spec[key], resources)
                request = Validator(spec["requestSchema"], registry=resources)
                response = Validator(spec["resultSchema"], registry=resources)
                request.validate(spec["exampleRequest"])
                for sample in samples[name]:
                    request.validate(sample["request"])
                    response.validate(sample["result"])
                if name in old:
                    mode_name = "compact" if mode else "full"
                    baseline = read(previous, db, "schema", *mode, name)
                    if name == "replay-forecast":
                        if not mode:
                            old_full, new_full = baseline["requestSchema"], spec["requestSchema"]
                        else:
                            path = "replay-forecast/compact/requestSchema"
                            expanded = expanded_replay_request(baseline["requestSchema"], spec["requestSchema"],
                                                               old_full, new_full, previous_result, result)
                            if expanded is not None:
                                comparison_copies[path] = expanded
                                changes.append({"path": path + "/properties/rows/items",
                                                "change": "inline row replaced by equivalent standalone /items",
                                                "review_required": False})
                    for key in ("requestSchema", "resultSchema"):
                        queue_comparison(baseline[key], spec[key], f"{name}/{mode_name}/{key}", key == "requestSchema")
        except Exception as exc:
            raise ValueError(f"{name}: {exc}") from exc

    for old_doc, new_doc, path, request in comparisons:
        differences = []
        compare(old_doc, comparison_copies.get(path, new_doc), path, request, differences)
        for target in changed_reference_targets(old_doc, new_doc, path, reference_targets):
            # A positive change at its definition may narrow a request under
            # not or oneOf. A pointer may even target otherwise ignored data.
            related = [item for item in differences
                       if item["path"] == target or item["path"].startswith(target + "/")]
            if related:
                for item in related:
                    item["review_required"] = True
            else:
                differences.append({"path": target, "change": "referenced schema changed", "review_required": True})
        changes.extend(differences)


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
        samples = load_samples(args.samples)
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
