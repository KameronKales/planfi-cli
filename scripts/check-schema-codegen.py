"""Verify Draft 2020-12 schemas, $ref pointers, bloat ceilings, and TS/Python codegen parity."""
import argparse
import ast
from concurrent.futures import ThreadPoolExecutor
from decimal import Decimal
from fractions import Fraction
from importlib.metadata import PackageNotFoundError, version
import json
import os
from pathlib import Path
import re
import subprocess
import sys
from tempfile import TemporaryDirectory
import typing
from urllib.parse import unquote

DRAFT_2020_12 = "https://json-schema.org/draft/2020-12/schema"
PLAN_SCHEMA_URI = "urn:planfi:schema:plan"

MAX_COMPACT_TOTAL_BYTES = 25_000
# Umbrella composite operations added after the 0.1.0-rc.28 baseline that legitimately
# embed multiple optional specialist request configs without inlining Plan.
COMPACT_TOTAL_OVERRIDES = {
    "household-opportunity-brief": 35_000,
}
MAX_PLAN_REF_COMPACT_TOTAL_BYTES = 15_000
MAX_FULL_TOTAL_BYTES = 512_000

USD_AMOUNT_PATTERN = r"^-?(0|[1-9][0-9]*)(\.[0-9]{1,2})?$"
UNIT_PRICE_AMOUNT_PATTERN = r"^-?(0|[1-9][0-9]*)(\.[0-9]+)?$"

TS_TOP_LEVEL_DECL_RE = re.compile(
    r"^(?:export\s+)?(?:type|interface)\s+([A-Za-z_][A-Za-z0-9_]*)\b"
)
TS_OPERATION_MAP_ENTRY_RE = re.compile(
    r'^\s*"([^"]+)"\s*:\s*\{\s*request\s*:\s*([A-Za-z_][A-Za-z0-9_]*)\s*;\s*result\s*:\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\s*;\s*$'
)


class GateError(Exception):
    """Raised when a verification invariant fails."""


def load_json(raw):
    """Parse JSON preserving decimal precision via Decimal (no IEEE 754 float loss)."""
    return json.loads(raw, parse_float=Decimal)


def format_compact_json(value):
    """Serialize parsed JSON (including Decimal) compactly without whitespace."""
    if isinstance(value, bool) or value is None:
        return json.dumps(value)
    if isinstance(value, Decimal):
        return str(value)
    if isinstance(value, int):
        return str(value)
    if isinstance(value, str):
        return json.dumps(value, ensure_ascii=False)
    if isinstance(value, dict):
        items = ",".join(
            f"{json.dumps(k, ensure_ascii=False)}:{format_compact_json(v)}"
            for k, v in value.items()
        )
        return "{" + items + "}"
    if isinstance(value, list):
        return "[" + ",".join(format_compact_json(v) for v in value) + "]"
    return json.dumps(value, ensure_ascii=False)


def compact_json_bytes(value):
    """Return UTF-8 byte length of compact-serialized JSON."""
    return len(format_compact_json(value).encode("utf-8"))


def operation_type_prefix(name):
    """Mirror cli.operationTypePrefix for PascalCase operation type prefixes."""
    out = []
    upper_next = True
    for ch in name:
        if ch in ("-", "_"):
            upper_next = True
            continue
        if upper_next and "a" <= ch <= "z":
            out.append(ch.upper())
            upper_next = False
            continue
        out.append(ch)
        upper_next = False
    return "".join(out)


def _escape_pointer_token(token):
    return str(token).replace("~", "~0").replace("/", "~1")


def resolve_json_pointer(doc, fragment):
    """Resolve an RFC 6901 JSON Pointer fragment ('' or '/...') within doc."""
    if fragment == "":
        target = doc
    else:
        if not fragment.startswith("/"):
            raise ValueError(f"invalid JSON Pointer {fragment!r}: must start with '/'")
        target = doc
        for raw_token in fragment[1:].split("/"):
            unescaped_url = unquote(raw_token)
            # Validate RFC 6901 tilde escapes before unescaping.
            idx = 0
            while idx < len(unescaped_url):
                if unescaped_url[idx] == "~":
                    if idx + 1 >= len(unescaped_url) or unescaped_url[idx + 1] not in ("0", "1"):
                        raise ValueError(f"invalid RFC 6901 escape in token {raw_token!r}")
                    idx += 2
                else:
                    idx += 1
            token = unescaped_url.replace("~1", "/").replace("~0", "~")
            if isinstance(target, dict):
                if token not in target:
                    raise KeyError(f"key {token!r} not found while resolving {fragment!r}")
                target = target[token]
            elif isinstance(target, list):
                if token != "0" and (not token.isdigit() or token.startswith("0")):
                    raise ValueError(f"invalid array index {token!r} while resolving {fragment!r}")
                pos = int(token)
                if pos < 0 or pos >= len(target):
                    raise IndexError(f"array index {pos} out of range while resolving {fragment!r}")
                target = target[pos]
            else:
                raise TypeError(f"cannot traverse non-container at token {token!r} in {fragment!r}")
    if not isinstance(target, (dict, bool)):
        raise TypeError(f"JSON Pointer {fragment!r} resolved to non-schema {type(target).__name__}")
    return target


def exact_validator_class():
    """Return Draft202012Validator extended with exact Decimal integer and Fraction multipleOf."""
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


def load_jsonschema_support(require_jsonschema=False):
    """Load optional jsonschema + referencing support; fail if required and missing."""
    try:
        from referencing import Registry
        from referencing.jsonschema import DRAFT202012
        validator_cls = exact_validator_class()
    except ImportError as exc:
        if require_jsonschema:
            raise GateError(
                f"--require-jsonschema was specified, but jsonschema/referencing could not be imported: {exc}"
            ) from exc
        return None
    versions = {}
    for pkg in ("jsonschema", "referencing"):
        try:
            versions[pkg] = version(pkg)
        except PackageNotFoundError:
            versions[pkg] = "unknown"
    return {
        "validator_cls": validator_cls,
        "Registry": Registry,
        "DRAFT202012": DRAFT202012,
        "versions": versions,
    }


def validate_catalog(reply):
    """Validate `planfi --json ops catalog` response envelope and ordering."""
    errors = []
    if not isinstance(reply, dict):
        return [], ["ops catalog: response is not a JSON object"]
    if reply.get("apiVersion") != 1:
        errors.append(f"ops catalog: expected apiVersion == 1, got {reply.get('apiVersion')!r}")
    if reply.get("ok") is not True:
        errors.append(f"ops catalog: expected ok is True, got {reply.get('ok')!r}")
    ops = reply.get("result")
    if not isinstance(ops, list) or not ops:
        errors.append("ops catalog: result must be a non-empty list")
        return [], errors

    seen = set()
    keys = []
    for idx, op in enumerate(ops):
        if not isinstance(op, dict):
            errors.append(f"ops catalog[{idx}]: entry is not an object")
            continue
        name = op.get("name")
        domain = op.get("domain")
        if not isinstance(name, str) or not name:
            errors.append(f"ops catalog[{idx}]: missing or empty name")
            continue
        if not isinstance(domain, str) or not domain:
            errors.append(f"ops catalog[{idx}] ({name}): missing or empty domain")
            continue
        if name in seen:
            errors.append(f"ops catalog: duplicate operation name {name!r}")
        seen.add(name)
        keys.append((domain, name))

    if keys != sorted(keys):
        errors.append("ops catalog: operations are not sorted by (domain, name)")
    return ops, errors


def validate_schema_refs(doc, doc_label, external_docs, *, expected_id=None):
    """Verify Draft 2020-12 $schema, optional $id, and resolve all $ref/$dynamicRef pointers."""
    errors = []
    internal_refs = 0
    external_refs = 0
    resolved_targets = []

    if not isinstance(doc, dict):
        return {
            "internal_refs": 0,
            "external_refs": 0,
            "resolved_targets": [],
            "external_uris": set(),
            "errors": [f"{doc_label}: root schema must be a JSON object"],
        }

    if doc.get("$schema") != DRAFT_2020_12:
        errors.append(
            f"{doc_label} (#/$schema): expected {DRAFT_2020_12!r}, got {doc.get('$schema')!r}"
        )
    if expected_id is not None and doc.get("$id") != expected_id:
        errors.append(
            f"{doc_label} (#/$id): expected {expected_id!r}, got {doc.get('$id')!r}"
        )

    external_uris = set()

    def walk(node, pointer):
        nonlocal internal_refs, external_refs
        if isinstance(node, dict):
            for ref_key in ("$ref", "$dynamicRef"):
                if ref_key in node:
                    ref_val = node[ref_key]
                    ref_ptr = f"{pointer}/{ref_key}"
                    if not isinstance(ref_val, str) or not ref_val:
                        errors.append(f"{doc_label} ({ref_ptr}): {ref_key} must be a non-empty string")
                        continue
                    if "#" in ref_val:
                        base_uri, fragment = ref_val.split("#", 1)
                    else:
                        base_uri, fragment = ref_val, ""
                    if base_uri == "":
                        internal_refs += 1
                        try:
                            target = resolve_json_pointer(doc, fragment)
                            resolved_targets.append((f"{doc_label} ({ref_ptr}) -> {ref_val}", target))
                        except Exception as exc:
                            errors.append(
                                f"{doc_label} ({ref_ptr}): dangling internal {ref_key} {ref_val!r}: {exc}"
                            )
                    elif base_uri.startswith("urn:planfi:schema:"):
                        external_refs += 1
                        external_uris.add(base_uri)
                        if base_uri not in external_docs:
                            errors.append(
                                f"{doc_label} ({ref_ptr}): dangling external {ref_key} {ref_val!r}: unknown resource {base_uri!r}"
                            )
                        else:
                            try:
                                target = resolve_json_pointer(external_docs[base_uri], fragment)
                                resolved_targets.append((f"{doc_label} ({ref_ptr}) -> {ref_val}", target))
                            except Exception as exc:
                                errors.append(
                                    f"{doc_label} ({ref_ptr}): dangling external {ref_key} {ref_val!r}: {exc}"
                                )
                    else:
                        errors.append(
                            f"{doc_label} ({ref_ptr}): unsupported URI scheme in {ref_key} {ref_val!r}"
                        )
            for key, value in node.items():
                walk(value, f"{pointer}/{_escape_pointer_token(key)}")
        elif isinstance(node, list):
            for idx, item in enumerate(node):
                walk(item, f"{pointer}/{idx}")

    walk(doc, "#")
    return {
        "internal_refs": internal_refs,
        "external_refs": external_refs,
        "resolved_targets": resolved_targets,
        "external_uris": external_uris,
        "errors": errors,
    }


def _schema_references_uri(doc, uri_prefix):
    if isinstance(doc, dict):
        for ref_key in ("$ref", "$dynamicRef"):
            val = doc.get(ref_key)
            if isinstance(val, str) and (val == uri_prefix or val.startswith(uri_prefix + "#")):
                return True
        return any(_schema_references_uri(v, uri_prefix) for v in doc.values())
    if isinstance(doc, list):
        return any(_schema_references_uri(item, uri_prefix) for item in doc)
    return False


def validate_bloat_guardrails(op_name, full_req, full_res, compact_req, compact_res):
    """Enforce compact/full schema size ceilings and plan-inlining bloat detection."""
    full_req_bytes = compact_json_bytes(full_req)
    full_res_bytes = compact_json_bytes(full_res)
    compact_req_bytes = compact_json_bytes(compact_req)
    compact_res_bytes = compact_json_bytes(compact_res)
    full_total = full_req_bytes + full_res_bytes
    compact_total = compact_req_bytes + compact_res_bytes
    plan_ref = _schema_references_uri(compact_req, PLAN_SCHEMA_URI) or _schema_references_uri(
        compact_res, PLAN_SCHEMA_URI
    )

    errors = []
    if compact_req_bytes > full_req_bytes:
        errors.append(
            f"{op_name} (requestSchema): compact ({compact_req_bytes}B) > full ({full_req_bytes}B)"
        )
    if compact_res_bytes > full_res_bytes:
        errors.append(
            f"{op_name} (resultSchema): compact ({compact_res_bytes}B) > full ({full_res_bytes}B)"
        )
    compact_ceiling = COMPACT_TOTAL_OVERRIDES.get(op_name, MAX_COMPACT_TOTAL_BYTES)
    if compact_total > compact_ceiling:
        errors.append(
            f"{op_name}: compact total {compact_total}B exceeds ceiling {compact_ceiling}B"
        )
    if full_total > MAX_FULL_TOTAL_BYTES:
        errors.append(
            f"{op_name}: full total {full_total}B exceeds ceiling {MAX_FULL_TOTAL_BYTES}B"
        )
    if plan_ref:
        if compact_total > MAX_PLAN_REF_COMPACT_TOTAL_BYTES:
            errors.append(
                f"{op_name}: plan-ref compact total {compact_total}B exceeds ceiling {MAX_PLAN_REF_COMPACT_TOTAL_BYTES}B"
            )
        if full_total <= compact_total * 2:
            errors.append(
                f"{op_name}: plan-ref full total ({full_total}B) must exceed 2x compact total ({compact_total}B); Plan may be inlined"
            )

    metrics = {
        "full_req_bytes": full_req_bytes,
        "full_res_bytes": full_res_bytes,
        "full_total_bytes": full_total,
        "compact_req_bytes": compact_req_bytes,
        "compact_res_bytes": compact_res_bytes,
        "compact_total_bytes": compact_total,
        "plan_ref": plan_ref,
    }
    return metrics, errors


def _check_closed_object(schema_node, label, required_keys, errors):
    if not isinstance(schema_node, dict):
        errors.append(f"{label}: expected object schema, got {type(schema_node).__name__}")
        return False
    ok = True
    if schema_node.get("type") != "object":
        errors.append(f"{label}: expected type == 'object', got {schema_node.get('type')!r}")
        ok = False
    if schema_node.get("additionalProperties") is not False:
        errors.append(
            f"{label}: expected additionalProperties is False, got {schema_node.get('additionalProperties')!r}"
        )
        ok = False
    req = set(schema_node.get("required") or [])
    if not required_keys.issubset(req):
        missing = sorted(required_keys - req)
        errors.append(f"{label}: missing required keys {missing}")
        ok = False
    return ok


def _check_live_instances(schema_node, label, valid_instances, invalid_instances, validator_cls, registry, errors):
    if validator_cls is None:
        return
    kwargs = {"registry": registry} if registry is not None else {}
    validator = validator_cls(schema_node, **kwargs)
    for idx, instance in enumerate(valid_instances):
        errs = list(validator.iter_errors(instance))
        if errs:
            errors.append(f"{label}: valid sample #{idx} rejected: {errs[0].message}")
    for idx, instance in enumerate(invalid_instances):
        if validator.is_valid(instance):
            errors.append(f"{label}: invalid sample #{idx} was unexpectedly accepted: {instance!r}")


def validate_wire_money_and_unions(schemas_by_op, validator_cls=None, registry=None):
    """Verify USD, UnitPrice, CurrencyAmount, Observation[T], and CurrencyValue invariants."""
    errors = []

    def get_subschema(op_name, section, pointer):
        op_data = schemas_by_op.get(op_name)
        if not isinstance(op_data, dict) or section not in op_data:
            errors.append(f"{op_name} ({section}{pointer}): missing operation schema")
            return None
        try:
            return resolve_json_pointer(op_data[section], pointer)
        except Exception as exc:
            errors.append(f"{op_name} ({section}{pointer}): failed to resolve path: {exc}")
            return None

    # 1. USD (set-opening-cash requestSchema.properties.amount)
    usd_label = "set-opening-cash requestSchema#/properties/amount (USD)"
    usd = get_subschema("set-opening-cash", "requestSchema", "/properties/amount")
    if usd is not None:
        _check_closed_object(usd, usd_label, {"currency", "amount"}, errors)
        props = usd.get("properties") or {}
        if props.get("currency", {}).get("const") != "USD":
            errors.append(f"{usd_label}: currency.const must be 'USD', got {props.get('currency')!r}")
        amt = props.get("amount") or {}
        if amt.get("type") != "string":
            errors.append(f"{usd_label}: amount.type must be 'string', got {amt.get('type')!r}")
        if amt.get("pattern") != USD_AMOUNT_PATTERN:
            errors.append(
                f"{usd_label}: amount.pattern must be {USD_AMOUNT_PATTERN!r}, got {amt.get('pattern')!r}"
            )
        else:
            pat = re.compile(amt["pattern"])
            for good in ("0.00", "-200.07"):
                if not pat.fullmatch(good):
                    errors.append(f"{usd_label}: pattern rejected valid USD amount {good!r}")
            for bad in ("10.007", "abc"):
                if pat.fullmatch(bad):
                    errors.append(f"{usd_label}: pattern accepted invalid USD amount {bad!r}")
        _check_live_instances(
            usd,
            usd_label,
            valid_instances=[
                {"currency": "USD", "amount": "0.00"},
                {"currency": "USD", "amount": "-200.07"},
            ],
            invalid_instances=[
                {"currency": "USD", "amount": "10.007"},
                {"currency": "EUR", "amount": "10.00"},
                {"currency": "USD", "amount": Decimal("10.00")},
            ],
            validator_cls=validator_cls,
            registry=registry,
            errors=errors,
        )

    # 2. UnitPrice (save-quotes requestSchema.properties.items.items.properties.price)
    up_label = "save-quotes requestSchema#/properties/items/items/properties/price (UnitPrice)"
    unit_price = get_subschema("save-quotes", "requestSchema", "/properties/items/items/properties/price")
    if unit_price is not None:
        _check_closed_object(unit_price, up_label, {"currency", "amount"}, errors)
        props = unit_price.get("properties") or {}
        if props.get("currency", {}).get("const") != "USD":
            errors.append(f"{up_label}: currency.const must be 'USD', got {props.get('currency')!r}")
        amt = props.get("amount") or {}
        if amt.get("type") != "string":
            errors.append(f"{up_label}: amount.type must be 'string', got {amt.get('type')!r}")
        if amt.get("pattern") != UNIT_PRICE_AMOUNT_PATTERN:
            errors.append(
                f"{up_label}: amount.pattern must be {UNIT_PRICE_AMOUNT_PATTERN!r}, got {amt.get('pattern')!r}"
            )
        else:
            pat = re.compile(amt["pattern"])
            if not pat.fullmatch("42.125"):
                errors.append(f"{up_label}: pattern rejected valid UnitPrice '42.125'")
            if pat.fullmatch("abc"):
                errors.append(f"{up_label}: pattern accepted invalid UnitPrice 'abc'")
        _check_live_instances(
            unit_price,
            up_label,
            valid_instances=[{"currency": "USD", "amount": "42.125"}],
            invalid_instances=[
                {"currency": "EUR", "amount": "42.125"},
                {"currency": "USD", "amount": "abc"},
            ],
            validator_cls=validator_cls,
            registry=registry,
            errors=errors,
        )

    # 3. CurrencyAmount (household-currency-report resultSchema.properties.knownNetWorth)
    ca_label = "household-currency-report resultSchema#/properties/knownNetWorth (CurrencyAmount)"
    ca = get_subschema("household-currency-report", "resultSchema", "/properties/knownNetWorth")
    if ca is not None:
        _check_closed_object(ca, ca_label, {"currency", "amount"}, errors)
        props = ca.get("properties") or {}
        cur = props.get("currency") or {}
        if cur.get("type") != "string" or "const" in cur:
            errors.append(
                f"{ca_label}: currency must be open string without const, got {cur!r}"
            )
        amt = props.get("amount") or {}
        if amt.get("type") != "string":
            errors.append(f"{ca_label}: amount.type must be 'string', got {amt.get('type')!r}")
        _check_live_instances(
            ca,
            ca_label,
            valid_instances=[{"currency": "GBP", "amount": "0.00"}],
            invalid_instances=[
                {"currency": "GBP", "amount": Decimal("0.00")},
                {"currency": "GBP", "amount": "0.00", "extra": True},
            ],
            validator_cls=validator_cls,
            registry=registry,
            errors=errors,
        )

    # 4. Observation[T] (budget-records resultSchema.properties.openingCash)
    obs_label = "budget-records resultSchema#/properties/openingCash (Observation[T])"
    obs = get_subschema("budget-records", "resultSchema", "/properties/openingCash")
    if obs is not None:
        branches = obs.get("oneOf")
        if not isinstance(branches, list) or len(branches) != 2:
            errors.append(f"{obs_label}: expected oneOf with 2 branches, got {branches!r}")
        else:
            by_status = {}
            for idx, branch in enumerate(branches):
                b_label = f"{obs_label}/oneOf[{idx}]"
                _check_closed_object(branch, b_label, {"status"}, errors)
                status_const = (branch.get("properties") or {}).get("status", {}).get("const")
                if status_const in ("unknown", "known"):
                    by_status[status_const] = branch
            if set(by_status.keys()) != {"unknown", "known"}:
                errors.append(
                    f"{obs_label}: oneOf branches must cover exactly 'unknown' and 'known', got {sorted(by_status.keys())}"
                )
            else:
                unk = by_status["unknown"]
                if "value" in (unk.get("properties") or {}):
                    errors.append(f"{obs_label}: 'unknown' branch must not define 'value'")
                kn = by_status["known"]
                if "value" not in (kn.get("properties") or {}) or "value" not in (kn.get("required") or []):
                    errors.append(f"{obs_label}: 'known' branch must require 'value'")
        _check_live_instances(
            obs,
            obs_label,
            valid_instances=[
                {"status": "unknown"},
                {
                    "status": "known",
                    "value": {
                        "date": "2026-01-01",
                        "amount": {"currency": "USD", "amount": "0.00"},
                        "revision": "1",
                    },
                },
            ],
            invalid_instances=[
                {
                    "status": "unknown",
                    "value": {
                        "date": "2026-01-01",
                        "amount": {"currency": "USD", "amount": "0.00"},
                        "revision": "1",
                    },
                },
                {"status": "known"},
            ],
            validator_cls=validator_cls,
            registry=registry,
            errors=errors,
        )

    # 5. CurrencyValue (household-currency-report resultSchema.properties.netWorth)
    cv_label = "household-currency-report resultSchema#/properties/netWorth (CurrencyValue)"
    cv = get_subschema("household-currency-report", "resultSchema", "/properties/netWorth")
    if cv is not None:
        branches = cv.get("oneOf")
        if not isinstance(branches, list) or len(branches) != 2:
            errors.append(f"{cv_label}: expected oneOf with 2 branches, got {branches!r}")
        else:
            by_status = {}
            for idx, branch in enumerate(branches):
                b_label = f"{cv_label}/oneOf[{idx}]"
                _check_closed_object(branch, b_label, {"status"}, errors)
                status_const = (branch.get("properties") or {}).get("status", {}).get("const")
                if status_const in ("unknown", "known"):
                    by_status[status_const] = branch
            if set(by_status.keys()) != {"unknown", "known"}:
                errors.append(
                    f"{cv_label}: oneOf branches must cover exactly 'known' and 'unknown', got {sorted(by_status.keys())}"
                )
            else:
                kn = by_status["known"]
                kn_props = kn.get("properties") or {}
                if "value" not in kn_props or "value" not in (kn.get("required") or []):
                    errors.append(f"{cv_label}: 'known' branch must require 'value'")
                else:
                    _check_closed_object(kn_props["value"], f"{cv_label}.known.value", {"currency", "amount"}, errors)
                    val_props = kn_props["value"].get("properties") or {}
                    if (val_props.get("currency") or {}).get("type") != "string" or "const" in (val_props.get("currency") or {}):
                        errors.append(f"{cv_label}.known.value: currency must be open string")
                    if (val_props.get("amount") or {}).get("type") != "string":
                        errors.append(f"{cv_label}.known.value: amount must be string")
                unk = by_status["unknown"]
                unk_props = unk.get("properties") or {}
                if "reason" not in unk_props or "reason" not in (unk.get("required") or []):
                    errors.append(f"{cv_label}: 'unknown' branch must require 'reason'")
                elif unk_props["reason"].get("type") != "string":
                    errors.append(f"{cv_label}: 'unknown' branch reason must be string")
                if "value" in unk_props:
                    errors.append(f"{cv_label}: 'unknown' branch must not define 'value'")
        _check_live_instances(
            cv,
            cv_label,
            valid_instances=[
                {"status": "unknown", "reason": "no-observed-accounts"},
                {"status": "known", "value": {"currency": "GBP", "amount": "0.00"}},
            ],
            invalid_instances=[
                {"status": "unknown"},
                {
                    "status": "unknown",
                    "reason": "x",
                    "value": {"currency": "GBP", "amount": "0.00"},
                },
            ],
            validator_cls=validator_cls,
            registry=registry,
            errors=errors,
        )

    return errors


def check_balanced_ts_delimiters(source, label):
    """Verify {}, [], () are balanced outside TS strings and comments."""
    pairs = {"{": "}", "[": "]", "(": ")"}
    closing = {"}": "{", "]": "[", ")": "("}
    stack = []
    i = 0
    n = len(source)
    line = 1
    while i < n:
        ch = source[i]
        if ch == "\n":
            line += 1
            i += 1
            continue
        # Line comment //
        if ch == "/" and i + 1 < n and source[i + 1] == "/":
            i += 2
            while i < n and source[i] != "\n":
                i += 1
            continue
        # Block comment /* ... */
        if ch == "/" and i + 1 < n and source[i + 1] == "*":
            i += 2
            while i + 1 < n and not (source[i] == "*" and source[i + 1] == "/"):
                if source[i] == "\n":
                    line += 1
                i += 1
            if i + 1 >= n:
                return [f"{label}: unterminated block comment at line {line}"]
            i += 2
            continue
        # String literal
        if ch in ('"', "'", "`"):
            quote = ch
            start_line = line
            i += 1
            while i < n:
                c = source[i]
                if c == "\\":
                    i += 2
                    continue
                if c == "\n":
                    line += 1
                if c == quote:
                    break
                i += 1
            if i >= n:
                return [f"{label}: unterminated string literal starting at line {start_line}"]
            i += 1
            continue
        if ch in pairs:
            stack.append((ch, line))
        elif ch in closing:
            if not stack or stack[-1][0] != closing[ch]:
                expected = pairs[stack[-1][0]] if stack else "none"
                return [f"{label}: unbalanced delimiter {ch!r} at line {line} (expected {expected!r})"]
            stack.pop()
        i += 1
    if stack:
        opener, start_line = stack[-1]
        return [f"{label}: unclosed delimiter {opener!r} opened at line {start_line}"]
    return []


def validate_typescript_bundle(source, expected_ops, mode_label, *, expect_plan, check_union_tokens=False):
    """Validate bundled TypeScript output for symbols, delimiters, OperationMap, and unions."""
    errors = []
    label = f"ops typescript {mode_label}"

    errors.extend(check_balanced_ts_delimiters(source, label))

    decls = {}
    decl_lines = {}
    for line_no, raw_line in enumerate(source.splitlines(), start=1):
        match = TS_TOP_LEVEL_DECL_RE.match(raw_line)
        if match:
            sym = match.group(1)
            decls[sym] = decls.get(sym, 0) + 1
            decl_lines.setdefault(sym, raw_line)
            if decls[sym] > 1:
                errors.append(f"{label}: duplicate top-level declaration {sym!r} at line {line_no}")

    plan_count = decls.get("Plan", 0)
    if expect_plan and plan_count != 1:
        errors.append(f"{label}: expected 'Plan' declared once, found {plan_count}")
    if not expect_plan and plan_count != 0:
        errors.append(f"{label}: expected 'Plan' absent, found {plan_count}")

    # Parse export interface OperationMap { ... }
    op_map = {}
    in_map = False
    found_map = False
    for raw_line in source.splitlines():
        if not in_map:
            if raw_line.strip().startswith("export interface OperationMap {"):
                in_map = True
                found_map = True
            continue
        if raw_line.strip() == "}":
            in_map = False
            break
        entry = TS_OPERATION_MAP_ENTRY_RE.match(raw_line)
        if entry:
            op_name, req_sym, res_sym = entry.groups()
            op_map[op_name] = (req_sym, res_sym)

    if not found_map:
        errors.append(f"{label}: missing 'export interface OperationMap'")
    else:
        expected_set = set(expected_ops)
        actual_set = set(op_map.keys())
        missing = sorted(expected_set - actual_set)
        extra = sorted(actual_set - expected_set)
        if missing:
            errors.append(f"{label}: OperationMap missing operations: {missing}")
        if extra:
            errors.append(f"{label}: OperationMap has unexpected operations: {extra}")
        for op_name in sorted(expected_set & actual_set):
            prefix = operation_type_prefix(op_name)
            want_req, want_res = f"{prefix}Request", f"{prefix}Result"
            got_req, got_res = op_map[op_name]
            if got_req != want_req or got_res != want_res:
                errors.append(
                    f"{label}: OperationMap[{op_name!r}] expected ({want_req}, {want_res}), got ({got_req}, {got_res})"
                )
            if want_req not in decls:
                errors.append(f"{label}: missing top-level declaration {want_req!r} for {op_name}")
            if want_res not in decls:
                errors.append(f"{label}: missing top-level declaration {want_res!r} for {op_name}")

    if check_union_tokens:
        token_checks = [
            ("BudgetRecordsResult", ['"openingCash"', '"status": "unknown"', '"status": "known"', '"value"']),
            ("HouseholdCurrencyReportResult", ['"netWorth"', '"status": "known"', '"status": "unknown"', '"reason": string']),
            ("SetOpeningCashRequest", ['"currency": "USD"', '"amount": string']),
            ("SaveQuotesRequest", ['"price"', '"currency": "USD"', '"amount": string']),
        ]
        for sym, tokens in token_checks:
            line = decl_lines.get(sym)
            if line is None:
                errors.append(f"{label}: missing declaration {sym!r}")
                continue
            for tok in tokens:
                if tok not in line:
                    errors.append(f"{label}: {sym} missing expected token {tok!r}")

    return errors


def validate_python_bundle(
    source,
    expected_ops,
    mode_label,
    *,
    expect_plan,
    expect_currency_amount=None,
    check_runtime_types=False,
):
    """Validate bundled Python TypedDict output via ast.parse, exec, and typing.get_type_hints."""
    errors = []
    label = f"ops python {mode_label}"

    try:
        tree = ast.parse(source)
    except SyntaxError as exc:
        return [f"{label}: SyntaxError at line {exc.lineno}: {exc.msg}"]

    top_level_counts = {}
    for node in tree.body:
        names = []
        if isinstance(node, (ast.ClassDef, ast.FunctionDef, ast.AsyncFunctionDef)):
            names.append(node.name)
        elif isinstance(node, ast.AnnAssign) and isinstance(node.target, ast.Name):
            names.append(node.target.id)
        elif isinstance(node, ast.Assign):
            for target in node.targets:
                if isinstance(target, ast.Name):
                    names.append(target.id)
        for name in names:
            top_level_counts[name] = top_level_counts.get(name, 0) + 1
            if top_level_counts[name] > 1:
                errors.append(f"{label}: duplicate top-level Python symbol {name!r} at line {node.lineno}")

    plan_count = top_level_counts.get("Plan", 0)
    if expect_plan and plan_count != 1:
        errors.append(f"{label}: expected 'Plan' defined once, found {plan_count}")
    if not expect_plan and plan_count != 0:
        errors.append(f"{label}: expected 'Plan' absent, found {plan_count}")

    if expect_currency_amount is False and top_level_counts.get("CurrencyAmount", 0) != 0:
        errors.append(f"{label}: expected unused 'CurrencyAmount' absent, found {top_level_counts['CurrencyAmount']}")

    ns = {"__name__": f"planfi_ops_{re.sub(r'[^A-Za-z0-9_]', '_', mode_label)}"}
    try:
        exec(compile(tree, f"<planfi-ops-{mode_label}>", "exec"), ns)
    except Exception as exc:
        errors.append(f"{label}: exec failed: {type(exc).__name__}: {exc}")
        return errors

    expected_set = set(expected_ops)
    if "OperationMap" not in ns:
        errors.append(f"{label}: missing OperationMap in executed namespace")
    else:
        req_keys = set(getattr(ns["OperationMap"], "__required_keys__", set()))
        if req_keys != expected_set:
            missing = sorted(expected_set - req_keys)
            extra = sorted(req_keys - expected_set)
            errors.append(
                f"{label}: OperationMap.__required_keys__ mismatch (missing={missing}, extra={extra})"
            )
        try:
            hints = typing.get_type_hints(ns["OperationMap"], globalns=ns, localns=ns, include_extras=True)
            if set(hints.keys()) != expected_set:
                errors.append(f"{label}: OperationMap resolved hints keys mismatch")
        except Exception as exc:
            errors.append(f"{label}: typing.get_type_hints(OperationMap) failed: {type(exc).__name__}: {exc}")

    if "OperationName" not in ns:
        errors.append(f"{label}: missing OperationName in executed namespace")
    else:
        op_names = set(typing.get_args(ns["OperationName"]))
        if op_names != expected_set:
            missing = sorted(expected_set - op_names)
            extra = sorted(op_names - expected_set)
            errors.append(f"{label}: OperationName mismatch (missing={missing}, extra={extra})")

    if check_runtime_types:
        for money_sym in ("USD", "CurrencyAmount"):
            if money_sym not in ns:
                errors.append(f"{label}: missing {money_sym} in namespace")
                continue
            req = set(getattr(ns[money_sym], "__required_keys__", set()))
            if req != {"currency", "amount"}:
                errors.append(f"{label}: {money_sym}.__required_keys__ expected {{'currency','amount'}}, got {sorted(req)}")
            try:
                m_hints = typing.get_type_hints(ns[money_sym], globalns=ns, localns=ns, include_extras=True)
                if money_sym == "USD" and typing.get_args(m_hints.get("currency")) != ("USD",):
                    errors.append(f"{label}: USD.currency expected Literal['USD'], got {m_hints.get('currency')!r}")
                if money_sym == "CurrencyAmount" and m_hints.get("currency") is not str:
                    errors.append(f"{label}: CurrencyAmount.currency expected str, got {m_hints.get('currency')!r}")
                if m_hints.get("amount") is not str:
                    errors.append(f"{label}: {money_sym}.amount expected str, got {m_hints.get('amount')!r}")
            except Exception as exc:
                errors.append(f"{label}: get_type_hints({money_sym}) failed: {exc}")

        for res_sym, required_fields in (
            ("BudgetRecordsResult", ("openingCash", "entries")),
            ("HouseholdCurrencyReportResult", ("netWorth", "knownNetWorth")),
        ):
            if res_sym not in ns:
                errors.append(f"{label}: missing {res_sym} in namespace")
                continue
            try:
                r_hints = typing.get_type_hints(ns[res_sym], globalns=ns, localns=ns, include_extras=True)
                for field in required_fields:
                    if field not in r_hints:
                        errors.append(f"{label}: {res_sym} missing resolved field {field!r}")
            except Exception as exc:
                errors.append(f"{label}: get_type_hints({res_sym}) failed: {exc}")

    return errors


def _run_cli(binary, db_path, *args):
    proc = subprocess.run(
        [str(binary), "--db", str(db_path), *args],
        capture_output=True,
        text=True,
        encoding="utf-8",
        check=False,
    )
    if proc.returncode != 0:
        raise GateError(
            f"command failed (exit {proc.returncode}): {binary} --db {db_path} {' '.join(args)}\n"
            f"stderr: {proc.stderr.strip()}\nstdout: {proc.stdout[:500].strip()}"
        )
    return proc.stdout


def _read_json_op(binary, db_path, *args):
    raw = _run_cli(binary, db_path, "--json", "ops", *args)
    reply = load_json(raw)
    if not isinstance(reply, dict) or reply.get("apiVersion") != 1 or reply.get("ok") is not True:
        raise GateError(f"ops {' '.join(args)}: did not return apiVersion=1 ok=true")
    return reply["result"]


def run_gate(binary, *, require_jsonschema=False, max_workers=None):
    """Run all schema and TS/Python codegen parity checks against a built planfi binary."""
    binary = Path(binary).resolve()
    if not binary.exists():
        raise GateError(f"planfi binary not found: {binary}")

    js_support = load_jsonschema_support(require_jsonschema=require_jsonschema)
    errors = []

    with TemporaryDirectory(prefix="planfi-schema-gate-") as tmpdir:
        db_path = Path(tmpdir) / "unopened.sqlite"

        # 1. Catalog integrity
        catalog_raw = _run_cli(binary, db_path, "--json", "ops", "catalog")
        catalog_reply = load_json(catalog_raw)
        ops, cat_errors = validate_catalog(catalog_reply)
        errors.extend(cat_errors)
        if not ops:
            raise GateError("; ".join(errors) or "empty ops catalog")

        op_names = [op["name"] for op in ops]
        ops_by_domain = {}
        for op in ops:
            ops_by_domain.setdefault(op["domain"], []).append(op["name"])

        # 2. Fetch plan schema and all per-op schemas concurrently (read-only CLI calls)
        plan_doc = _read_json_op(binary, db_path, "schema", "plan")
        workers = max_workers or min(8, max(2, os.cpu_count() or 4))

        def fetch_op(name):
            full_spec = _read_json_op(binary, db_path, "schema", "-example", name)
            compact_spec = _read_json_op(binary, db_path, "schema", "-compact", name)
            result_doc = _read_json_op(binary, db_path, "schema", "-result", name)
            return name, full_spec, compact_spec, result_doc

        fetched = {}
        with ThreadPoolExecutor(max_workers=workers) as pool:
            for name, full_spec, compact_spec, result_doc in pool.map(fetch_op, op_names):
                fetched[name] = (full_spec, compact_spec, result_doc)

        # Build external document map for urn:planfi:schema:* resolution
        external_docs = {PLAN_SCHEMA_URI: plan_doc}
        for name in op_names:
            external_docs[f"urn:planfi:schema:{name}:result"] = fetched[name][2]

        # Validate plan schema refs
        total_internal_refs = 0
        total_external_refs = 0
        all_resolved_targets = []

        plan_ref_res = validate_schema_refs(plan_doc, "plan", external_docs)
        total_internal_refs += plan_ref_res["internal_refs"]
        total_external_refs += plan_ref_res["external_refs"]
        all_resolved_targets.extend(plan_ref_res["resolved_targets"])
        errors.extend(plan_ref_res["errors"])

        # Optional jsonschema/referencing registry setup
        validator_cls = None
        base_registry = None
        draft202012 = None
        if js_support is not None:
            validator_cls = js_support["validator_cls"]
            Registry = js_support["Registry"]
            draft202012 = js_support["DRAFT202012"]
            base_registry = Registry().with_resource(PLAN_SCHEMA_URI, draft202012.create_resource(plan_doc))
            for name in op_names:
                uri = f"urn:planfi:schema:{name}:result"
                base_registry = base_registry.with_resource(uri, draft202012.create_resource(fetched[name][2]))
            try:
                validator_cls.check_schema(plan_doc)
            except Exception as exc:
                errors.append(f"plan: Draft 2020-12 check_schema failed: {exc}")

        # 2b & 3. Per-op schema ref checks, metaschema/example validation, and bloat guardrails
        max_full_total = 0
        max_full_op = ""
        max_compact_total = 0
        max_compact_op = ""
        plan_ref_ops = 0
        max_plan_ref_compact = 0
        examples_validated = 0

        full_schemas_by_op = {}
        for name in op_names:
            full_spec, compact_spec, result_doc = fetched[name]
            full_req = full_spec["requestSchema"]
            full_res = full_spec["resultSchema"]
            compact_req = compact_spec["requestSchema"]
            compact_res = compact_spec["resultSchema"]
            example_req = full_spec.get("exampleRequest")
            full_schemas_by_op[name] = {"requestSchema": full_req, "resultSchema": full_res}

            res_uri = f"urn:planfi:schema:{name}:result"
            for doc, doc_label, exp_id in (
                (result_doc, f"{name}/standaloneResult", res_uri),
                (full_req, f"{name}/full/requestSchema", None),
                (full_res, f"{name}/full/resultSchema", None),
                (compact_req, f"{name}/compact/requestSchema", None),
                (compact_res, f"{name}/compact/resultSchema", None),
            ):
                ref_res = validate_schema_refs(doc, doc_label, external_docs, expected_id=exp_id)
                total_internal_refs += ref_res["internal_refs"]
                total_external_refs += ref_res["external_refs"]
                all_resolved_targets.extend(ref_res["resolved_targets"])
                errors.extend(ref_res["errors"])
                if validator_cls is not None:
                    try:
                        validator_cls.check_schema(doc)
                    except Exception as exc:
                        errors.append(f"{doc_label}: Draft 2020-12 check_schema failed: {exc}")

            if validator_cls is not None:
                if "exampleRequest" not in full_spec:
                    errors.append(f"{name}: missing exampleRequest in ops schema -example")
                else:
                    for mode_name, req_schema in (("full", full_req), ("compact", compact_req)):
                        try:
                            validator_cls(req_schema, registry=base_registry).validate(example_req)
                        except Exception as exc:
                            errors.append(
                                f"{name} ({mode_name} requestSchema): exampleRequest failed validation: {exc}"
                            )
                    examples_validated += 1

            metrics, bloat_errors = validate_bloat_guardrails(
                name, full_req, full_res, compact_req, compact_res
            )
            errors.extend(bloat_errors)
            if metrics["full_total_bytes"] > max_full_total:
                max_full_total = metrics["full_total_bytes"]
                max_full_op = name
            if metrics["compact_total_bytes"] > max_compact_total:
                max_compact_total = metrics["compact_total_bytes"]
                max_compact_op = name
            if metrics["plan_ref"]:
                plan_ref_ops += 1
                if metrics["compact_total_bytes"] > max_plan_ref_compact:
                    max_plan_ref_compact = metrics["compact_total_bytes"]

        # Check all resolved $ref targets with Draft202012Validator.check_schema
        if validator_cls is not None:
            checked_ids = set()
            for target_label, target_schema in all_resolved_targets:
                node_id = id(target_schema)
                if node_id in checked_ids:
                    continue
                checked_ids.add(node_id)
                try:
                    validator_cls.check_schema(target_schema)
                except Exception as exc:
                    errors.append(f"{target_label}: resolved $ref target failed check_schema: {exc}")

        # 4. Wire money & discriminated union invariants
        errors.extend(
            validate_wire_money_and_unions(
                full_schemas_by_op,
                validator_cls=validator_cls,
                registry=base_registry,
            )
        )

        # 5. TypeScript bundled codegen (-all, -domain forecast, -domain quotes)
        ts_all_1 = _run_cli(binary, db_path, "ops", "typescript", "-all")
        ts_all_2 = _run_cli(binary, db_path, "ops", "typescript", "-all")
        if ts_all_1 != ts_all_2:
            errors.append("ops typescript -all: output is not byte-for-byte deterministic across 2 runs")
        errors.extend(
            validate_typescript_bundle(
                ts_all_1, op_names, "-all", expect_plan=True, check_union_tokens=True
            )
        )

        ts_forecast = _run_cli(binary, db_path, "ops", "typescript", "-domain", "forecast")
        errors.extend(
            validate_typescript_bundle(
                ts_forecast, ops_by_domain.get("forecast", []), "-domain forecast", expect_plan=True
            )
        )

        ts_quotes = _run_cli(binary, db_path, "ops", "typescript", "-domain", "quotes")
        errors.extend(
            validate_typescript_bundle(
                ts_quotes, ops_by_domain.get("quotes", []), "-domain quotes", expect_plan=False
            )
        )

        # 6. Python bundled codegen (-all, -domain forecast, -domain quotes)
        py_all_1 = _run_cli(binary, db_path, "ops", "python", "-all")
        py_all_2 = _run_cli(binary, db_path, "ops", "python", "-all")
        if py_all_1 != py_all_2:
            errors.append("ops python -all: output is not byte-for-byte deterministic across 2 runs")
        errors.extend(
            validate_python_bundle(
                py_all_1,
                op_names,
                "-all",
                expect_plan=True,
                expect_currency_amount=True,
                check_runtime_types=True,
            )
        )

        py_forecast = _run_cli(binary, db_path, "ops", "python", "-domain", "forecast")
        errors.extend(
            validate_python_bundle(
                py_forecast, ops_by_domain.get("forecast", []), "-domain forecast", expect_plan=True
            )
        )

        py_quotes = _run_cli(binary, db_path, "ops", "python", "-domain", "quotes")
        errors.extend(
            validate_python_bundle(
                py_quotes,
                ops_by_domain.get("quotes", []),
                "-domain quotes",
                expect_plan=False,
                expect_currency_amount=False,
            )
        )

        # Assert unopened DB was never created
        db_created = db_path.exists()
        if db_created:
            errors.append(f"unexpected DB side effect: {db_path} was created during read-only checks")

    report = {
        "ok": len(errors) == 0,
        "binary": str(binary),
        "operation_count": len(op_names),
        "domains": {d: len(v) for d, v in sorted(ops_by_domain.items())},
        "jsonschema_mode": "active" if js_support is not None else "skipped",
        "validators": js_support["versions"] if js_support is not None else {},
        "refs": {
            "internal": total_internal_refs,
            "external": total_external_refs,
            "total": total_internal_refs + total_external_refs,
        },
        "examples_validated": examples_validated,
        "bloat": {
            "max_full_total_bytes": max_full_total,
            "max_full_op": max_full_op,
            "max_compact_total_bytes": max_compact_total,
            "max_compact_op": max_compact_op,
            "plan_ref_ops": plan_ref_ops,
            "max_plan_ref_compact_bytes": max_plan_ref_compact,
        },
        "codegen": {
            "typescript_all_bytes": len(ts_all_1.encode("utf-8")),
            "python_all_bytes": len(py_all_1.encode("utf-8")),
            "typescript_deterministic": ts_all_1 == ts_all_2,
            "python_deterministic": py_all_1 == py_all_2,
        },
        "db_untouched": not db_created,
        "errors": errors,
    }
    return report


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path, help="Path to the compiled planfi binary")
    parser.add_argument(
        "--require-jsonschema",
        action="store_true",
        help="Fail non-zero if jsonschema/referencing are not installed",
    )
    parser.add_argument(
        "--json-out",
        type=Path,
        default=None,
        help="Optional path to write a machine-readable JSON verification report",
    )
    args = parser.parse_args(argv)

    try:
        report = run_gate(args.binary, require_jsonschema=args.require_jsonschema)
    except GateError as exc:
        print(f"FAIL: {exc}", file=sys.stderr)
        if args.json_out is not None:
            args.json_out.parent.mkdir(parents=True, exist_ok=True)
            args.json_out.write_text(
                json.dumps({"ok": False, "errors": [str(exc)]}, indent=2) + "\n",
                encoding="utf-8",
            )
        return 1

    if args.json_out is not None:
        args.json_out.parent.mkdir(parents=True, exist_ok=True)
        args.json_out.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")

    js_status = (
        f"Draft 2020-12 active ({report['validators']}, {report['examples_validated']} examples)"
        if report["jsonschema_mode"] == "active"
        else "Draft 2020-12 metaschema/example checks SKIPPED (jsonschema/referencing not installed; pass --require-jsonschema to enforce)"
    )
    print(
        f"Schema & codegen parity gate: {report['operation_count']} operations checked | "
        f"{js_status} | "
        f"$refs resolved: {report['refs']['total']} (internal={report['refs']['internal']}, external={report['refs']['external']}) | "
        f"max full={report['bloat']['max_full_total_bytes']}B ({report['bloat']['max_full_op']}), "
        f"max compact={report['bloat']['max_compact_total_bytes']}B ({report['bloat']['max_compact_op']}), "
        f"plan-ref ops={report['bloat']['plan_ref_ops']} (max compact={report['bloat']['max_plan_ref_compact_bytes']}B) | "
        f"TS -all={report['codegen']['typescript_all_bytes']}B, Python -all={report['codegen']['python_all_bytes']}B | "
        f"DB untouched={report['db_untouched']}"
    )

    if report["errors"]:
        for err in report["errors"]:
            print(f"ERROR: {err}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
