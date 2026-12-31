"""Run source-backed decision cases against a PlanFi executable, offline."""
import argparse
import copy
import hashlib
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


DEFAULT_SUITE = Path(__file__).with_name("planning-conformance.json")


def keys(pointer):
    if not pointer.startswith("/"):
        raise ValueError(f"Expected a JSON pointer, got {pointer!r}")
    return [part.replace("~1", "/").replace("~0", "~") for part in pointer[1:].split("/")]


def index(value, key):
    return int(key) if isinstance(value, list) else key


def lookup(value, path):
    for key in path:
        value = value[index(value, key)]
    return value


def differences(path, expected, actual):
    """Object expectations select fields. Array expectations also enforce order and length."""
    if isinstance(expected, dict) and isinstance(actual, dict):
        for key, item in expected.items():
            if key not in actual:
                yield f"{path}/{key}: missing field"
            else:
                yield from differences(f"{path}/{key}", item, actual[key])
    elif isinstance(expected, list) and isinstance(actual, list) and len(expected) == len(actual):
        for i, (want, got) in enumerate(zip(expected, actual)):
            yield from differences(f"{path}/{i}", want, got)
    elif expected != actual or isinstance(expected, bool) != isinstance(actual, bool):
        yield f"{path}: expected {expected!r}, got {actual!r}"


def run_mcp_session(binary, work, command, messages=None, *, stdin=None, expect_error=False):
    raw_in = stdin if stdin is not None else "\n".join(json.dumps(m) for m in (messages or [])) + "\n"
    proc = subprocess.run([binary, "--db", str(work / "case.sqlite"), *command],
                          input=raw_in, capture_output=True, text=True, cwd=work, timeout=30)
    if expect_error:
        if proc.returncode == 0:
            raise ValueError(f"{' '.join(command)} expected error, got exit 0")
        return {"returncode": proc.returncode, "stderr": proc.stderr, "stdout": proc.stdout}
    if proc.returncode != 0:
        raise ValueError(f"{' '.join(command)} exit {proc.returncode}: {proc.stderr or proc.stdout}")
    responses = []
    for line in proc.stdout.splitlines():
        line = line.strip()
        if not line:
            continue
        msg = json.loads(line)
        res = msg.get("result")
        if isinstance(res, dict):
            content = res.get("content")
            if isinstance(content, list) and content and isinstance(content[0], dict) and content[0].get("type") == "text":
                try:
                    res["decoded"] = json.loads(content[0]["text"])
                except (KeyError, TypeError, ValueError):
                    pass
        responses.append(msg)
    return responses


def run_request(binary, work, command, request=None, *, stdin=None, expect_error=False):
    if command and command[0] == "mcp":
        return run_mcp_session(binary, work, command, request, stdin=stdin, expect_error=expect_error)
    proc = subprocess.run([binary, "--db", str(work / "case.sqlite"), "--json", *command],
                          input=stdin if stdin is not None else json.dumps(request), capture_output=True, text=True, cwd=work, timeout=30)
    reply = json.loads(proc.stdout)
    if expect_error:
        if proc.returncode == 0 or reply.get("apiVersion") != 1 or reply.get("ok") is not False or not isinstance(reply.get("error"), dict):
            raise ValueError(f"{' '.join(command)} expected error, got exit {proc.returncode}: {reply}")
        return reply["error"]
    if proc.returncode or reply.get("apiVersion") != 1 or reply.get("ok") is not True:
        raise ValueError(f"{' '.join(command)} exit {proc.returncode}: {reply.get('error', proc.stderr)}")
    return reply["result"]


def check_expectations(expected_map, actual_root):
    failures = []
    for pointer, expected in expected_map.items():
        try:
            actual = lookup(actual_root, keys(pointer))
        except (IndexError, KeyError, TypeError):
            failures.append(f"{pointer}: missing field (expected {expected!r})")
            continue
        failures.extend(differences(pointer, expected, actual))
    return failures


def set_target(obj, field, value):
    value = copy.deepcopy(value)
    if field.startswith("/"):
        path = keys(field)
        parent = lookup(obj, path[:-1])
        parent[index(parent, path[-1])] = value
    else:
        obj[field] = value


def check(binary, work, group, case):
    request = copy.deepcopy(case.get("input", group["input"]))
    for pointer in case.get("omit", []):
        path = keys(pointer)
        parent = lookup(request, path[:-1])
        del parent[index(parent, path[-1])]
    previous = None
    saved = {}
    for step in (*group.get("setup", []), *case.get("setup", [])):
        expect_err = step.get("expect_error")
        if "stdin" in step:
            step_res = run_request(binary, work, step["command"], stdin=step["stdin"], expect_error=bool(expect_err))
        elif "command" in step:
            step_input = copy.deepcopy(step.get("input"))
            for field, pointer in step.get("fromPrevious", {}).items():
                set_target(step_input, field, lookup(previous, keys(pointer)))
            for field, ref in step.get("fromSaved", {}).items():
                set_target(step_input, field, lookup(saved[ref[0]], keys(ref[1])))
            step_res = run_request(binary, work, step["command"], step_input, expect_error=bool(expect_err))
        else:
            step_request = copy.deepcopy(step["input"])
            for field, pointer in step.get("fromPrevious", {}).items():
                set_target(step_request, field, lookup(previous, keys(pointer)))
            for field, ref in step.get("fromSaved", {}).items():
                set_target(step_request, field, lookup(saved[ref[0]], keys(ref[1])))
            step_res = run_request(binary, work, ["ops", step["operation"]], step_request, expect_error=bool(expect_err))
        if isinstance(expect_err, dict):
            step_failures = check_expectations(expect_err, step_res)
            if step_failures:
                raise ValueError("Setup expected error mismatch: " + "; ".join(step_failures))
        if not expect_err:
            previous = step_res
            if "saveAs" in step:
                saved[step["saveAs"]] = step_res
    for field, pointer in case.get("fromPrevious", {}).items():
        set_target(request, field, lookup(previous, keys(pointer)))
    for field, ref in case.get("fromSaved", {}).items():
        set_target(request, field, lookup(saved[ref[0]], keys(ref[1])))
    for pointer, new in case["changes"].items():
        path = keys(pointer)
        parent = lookup(request, path[:-1])
        key = index(parent, path[-1])
        if isinstance(parent, dict) and key not in parent:
            raise ValueError(f"Unknown fixture input {pointer}")
        parent[key] = new
    command = case.get("command", group["command"])
    result = run_request(binary, work, command, request, expect_error=bool(case.get("expect_error")))
    if not case["expected"]:
        raise ValueError("A supported case requires at least one expected result")
    failures = check_expectations(case["expected"], result)
    for pointer in case.get("absent", []):
        try:
            actual = lookup(result, keys(pointer))
        except (IndexError, KeyError, TypeError):
            continue
        failures.append(f"{pointer}: expected field to be absent, got {actual!r}")

    def resolve_text(root, pointer):
        if pointer == "":
            return json.dumps(root, sort_keys=True)
        val = lookup(root, keys(pointer))
        return val if isinstance(val, str) else json.dumps(val, sort_keys=True)

    for pointer, needles in case.get("contains", {}).items():
        try:
            haystack = resolve_text(result, pointer)
        except (IndexError, KeyError, TypeError):
            failures.append(f"{pointer}: missing field for contains check")
            continue
        for needle in ([needles] if isinstance(needles, str) else needles):
            if needle not in haystack:
                failures.append(f"{pointer or '$'}: expected substring {needle!r} not found")

    for pointer, needles in case.get("not_contains", {}).items():
        try:
            haystack = resolve_text(result, pointer)
        except (IndexError, KeyError, TypeError):
            failures.append(f"{pointer}: missing field for not_contains check")
            continue
        for needle in ([needles] if isinstance(needles, str) else needles):
            if needle in haystack:
                failures.append(f"{pointer or '$'}: forbidden substring {needle!r} found")

    for pointer, needles in case.get("not_contains_ci", {}).items():
        try:
            haystack = resolve_text(result, pointer).lower()
        except (IndexError, KeyError, TypeError):
            failures.append(f"{pointer}: missing field for not_contains_ci check")
            continue
        for needle in ([needles] if isinstance(needles, str) else needles):
            if needle.lower() in haystack:
                failures.append(f"{pointer or '$'}: forbidden substring (ci) {needle!r} found")

    for saved_name, pointer_map in case.get("equals_saved", {}).items():
        if saved_name not in saved:
            failures.append(f"equals_saved: unknown saved snapshot {saved_name!r}")
            continue
        saved_root = saved[saved_name]
        for actual_ptr, saved_ptr in pointer_map.items():
            try:
                actual_val = result if actual_ptr == "" else lookup(result, keys(actual_ptr))
                saved_val = saved_root if saved_ptr == "" else lookup(saved_root, keys(saved_ptr))
            except (IndexError, KeyError, TypeError):
                failures.append(f"equals_saved[{saved_name}]: missing pointer {actual_ptr!r} or {saved_ptr!r}")
                continue
            if actual_val != saved_val or isinstance(actual_val, bool) != isinstance(saved_val, bool):
                failures.append(f"{actual_ptr or '$'}: expected exact equality with saved {saved_name!r} ({saved_ptr or '$'})")
    return failures


def run(binary, suite, work):
    if suite["suite_version"] != 1:
        raise ValueError("Unsupported suite version")
    version = subprocess.check_output([binary, "version"], text=True, cwd=work, timeout=30).strip()
    digest = hashlib.sha256(binary.read_bytes()).hexdigest()
    print(f"{version} | sha256 {digest} | suite {suite['suite_version']}")
    results = []
    seen = set()
    for group in suite["groups"]:
        for field in ("id", "edition", "scope", "authority", "assumptions", "units", "derivation", "cases", "command"):
            if not group.get(field):
                raise ValueError(f"Group missing {field}")
        if group["kind"] not in ("statute", "household_policy", "model_assumption"):
            raise ValueError(f"Unknown case kind: {group['kind']}")
        for case in group["cases"]:
            name = f"{group['id']}/{case['id']}"
            if name in seen:
                raise ValueError(f"Duplicate case: {name}")
            seen.add(name)
            if "unsupported" in case:
                if not case.get("expected_behavior") or not case["unsupported"] or "expected" in case:
                    raise ValueError(f"Invalid coverage gap: {name}")
                status, details = "UNSUPPORTED", [case["unsupported"], case["expected_behavior"]]
            else:
                with TemporaryDirectory(dir=work) as directory:
                    try:
                        details = check(binary, Path(directory), group, case)
                    except (ValueError, IndexError, KeyError, TypeError, subprocess.SubprocessError) as error:
                        details = [str(error)]
                status = "FAIL" if details else "PASS"
                if not details and case.get("missing_input"):
                    status, details = "INSUFFICIENT_INPUT", [case["missing_input"]]
            results.append(dict(id=name, kind=group["kind"], edition=group["edition"], status=status, details=details))
            print(f"{status} {name}", *details, sep="  ")
    counts = {s: sum(row["status"] == s for row in results) for s in ("PASS", "FAIL", "UNSUPPORTED", "INSUFFICIENT_INPUT")}
    print(f"{counts['PASS']} passed, {counts['FAIL']} failed, {counts['UNSUPPORTED']} unsupported, "
          f"{counts['INSUFFICIENT_INPUT']} insufficient input")
    return dict(binary_version=version, binary_sha256=digest, suite_version=suite["suite_version"],
                counts=counts, results=results)


def load_suite(suite_path):
    suite = json.loads(suite_path.read_text())
    groups = list(suite.get("groups", []))
    seen_group_ids = {g.get("id") for g in groups if g.get("id")}
    groups_dir = suite_path.with_name("groups")
    if groups_dir.is_dir():
        for path in sorted(groups_dir.glob("*.json")):
            payload = json.loads(path.read_text())
            entries = payload["groups"] if isinstance(payload, dict) and "groups" in payload else [payload]
            for g in entries:
                gid = g.get("id")
                if gid in seen_group_ids:
                    raise ValueError(f"Duplicate conformance group {gid!r} in {path.name}")
                if gid:
                    seen_group_ids.add(gid)
                groups.append(g)
    suite["groups"] = groups
    return suite


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("--suite", type=Path, default=DEFAULT_SUITE)
    parser.add_argument("--report", type=Path, help="Write case-level evidence as JSON")
    args = parser.parse_args()
    with TemporaryDirectory() as work:
        report = run(args.binary.resolve(), load_suite(args.suite), Path(work))
    if args.report:
        args.report.write_text(json.dumps(report, indent=2) + "\n")
    return int(report["counts"]["FAIL"] > 0 or report["counts"]["PASS"] == 0)


if __name__ == "__main__":
    raise SystemExit(main())
