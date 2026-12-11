"""Negative-control unit tests for scripts/check-schema-codegen.py."""
from copy import deepcopy
import importlib.util
from pathlib import Path
import sys
import unittest
from unittest import mock

SCRIPT_PATH = Path(__file__).resolve().with_name("check-schema-codegen.py")
SPEC = importlib.util.spec_from_file_location("check_schema_codegen", SCRIPT_PATH)
GATE = importlib.util.module_from_spec(SPEC)
assert SPEC.loader is not None
SPEC.loader.exec_module(GATE)

DRAFT = GATE.DRAFT_2020_12


def make_valid_wire_schemas():
    return {
        "set-opening-cash": {
            "requestSchema": {
                "$schema": DRAFT,
                "type": "object",
                "additionalProperties": False,
                "required": ["date", "amount"],
                "properties": {
                    "date": {"type": "string", "format": "date"},
                    "amount": {
                        "type": "object",
                        "additionalProperties": False,
                        "required": ["currency", "amount"],
                        "properties": {
                            "currency": {"const": "USD"},
                            "amount": {
                                "type": "string",
                                "pattern": GATE.USD_AMOUNT_PATTERN,
                            },
                        },
                    },
                },
            },
            "resultSchema": {"$schema": DRAFT, "type": "object"},
        },
        "save-quotes": {
            "requestSchema": {
                "$schema": DRAFT,
                "type": "object",
                "additionalProperties": False,
                "required": ["items"],
                "properties": {
                    "items": {
                        "type": "array",
                        "items": {
                            "type": "object",
                            "additionalProperties": False,
                            "required": ["symbol", "price"],
                            "properties": {
                                "symbol": {"type": "string"},
                                "price": {
                                    "type": "object",
                                    "additionalProperties": False,
                                    "required": ["currency", "amount"],
                                    "properties": {
                                        "currency": {"const": "USD"},
                                        "amount": {
                                            "type": "string",
                                            "pattern": GATE.UNIT_PRICE_AMOUNT_PATTERN,
                                        },
                                    },
                                },
                            },
                        },
                    }
                },
            },
            "resultSchema": {"$schema": DRAFT, "type": "array"},
        },
        "budget-records": {
            "requestSchema": {"$schema": DRAFT, "type": "object"},
            "resultSchema": {
                "$schema": DRAFT,
                "type": "object",
                "additionalProperties": False,
                "required": ["openingCash", "entries"],
                "properties": {
                    "entries": {"type": "array"},
                    "openingCash": {
                        "oneOf": [
                            {
                                "type": "object",
                                "additionalProperties": False,
                                "required": ["status"],
                                "properties": {"status": {"const": "unknown"}},
                            },
                            {
                                "type": "object",
                                "additionalProperties": False,
                                "required": ["status", "value"],
                                "properties": {
                                    "status": {"const": "known"},
                                    "value": {
                                        "type": "object",
                                        "additionalProperties": False,
                                        "required": ["date", "amount", "revision"],
                                        "properties": {
                                            "date": {"type": "string"},
                                            "revision": {"type": "string"},
                                            "amount": {
                                                "type": "object",
                                                "additionalProperties": False,
                                                "required": ["currency", "amount"],
                                                "properties": {
                                                    "currency": {"const": "USD"},
                                                    "amount": {
                                                        "type": "string",
                                                        "pattern": GATE.USD_AMOUNT_PATTERN,
                                                    },
                                                },
                                            },
                                        },
                                    },
                                },
                            },
                        ]
                    },
                },
            },
        },
        "household-currency-report": {
            "requestSchema": {"$schema": DRAFT, "type": "object"},
            "resultSchema": {
                "$schema": DRAFT,
                "type": "object",
                "additionalProperties": False,
                "required": ["knownNetWorth", "netWorth"],
                "properties": {
                    "knownNetWorth": {
                        "type": "object",
                        "additionalProperties": False,
                        "required": ["currency", "amount"],
                        "properties": {
                            "currency": {"type": "string"},
                            "amount": {"type": "string"},
                        },
                    },
                    "netWorth": {
                        "oneOf": [
                            {
                                "type": "object",
                                "additionalProperties": False,
                                "required": ["status", "value"],
                                "properties": {
                                    "status": {"const": "known"},
                                    "value": {
                                        "type": "object",
                                        "additionalProperties": False,
                                        "required": ["currency", "amount"],
                                        "properties": {
                                            "currency": {"type": "string"},
                                            "amount": {"type": "string"},
                                        },
                                    },
                                },
                            },
                            {
                                "type": "object",
                                "additionalProperties": False,
                                "required": ["status", "reason"],
                                "properties": {
                                    "status": {"const": "unknown"},
                                    "reason": {"type": "string"},
                                },
                            },
                        ]
                    },
                },
            },
        },
    }


def make_valid_ts_bundle():
    return """// PlanFi operations (domain: quotes). Generated from the installed CLI.
export type ListQuotesRequest = { "symbol"?: string };
export type ListQuotesResult = Array<{ "symbol": string }>;
export type SaveQuotesRequest = { "items": Array<{ "price": { "amount": string; "currency": "USD" } }> };
export type SaveQuotesResult = Array<{ "symbol": string }>;
export interface OperationMap {
  "list-quotes": { request: ListQuotesRequest; result: ListQuotesResult };
  "save-quotes": { request: SaveQuotesRequest; result: SaveQuotesResult };
}
"""


def make_valid_py_bundle():
    return '''# PlanFi operations (domain: quotes). Generated from the installed CLI.
from __future__ import annotations

from typing import Generic, Literal, Never, NotRequired, TypeAlias, TypedDict, TypeVar

TRequest = TypeVar("TRequest")
TResult = TypeVar("TResult")


class USD(TypedDict):
    currency: Literal["USD"]
    amount: str


class ListQuotesRequest(TypedDict):
    symbol: NotRequired[str]


ListQuotesResult: TypeAlias = list[dict[str, str]]


class SaveQuotesRequest(TypedDict):
    price: USD


SaveQuotesResult: TypeAlias = list[dict[str, str]]


class OperationSpec(TypedDict, Generic[TRequest, TResult]):
    request: TRequest
    result: TResult


OperationMap = TypedDict("OperationMap", {
    "list-quotes": OperationSpec[ListQuotesRequest, ListQuotesResult],
    "save-quotes": OperationSpec[SaveQuotesRequest, SaveQuotesResult],
}, total=True)


OperationName: TypeAlias = Literal["list-quotes", "save-quotes"]
'''


class TestSchemaCodegenNegativeControls(unittest.TestCase):
    # (1) Dangling urn:planfi:schema:* $ref or invalid JSON Pointer
    def test_1_dangling_external_urn_ref_rejected(self):
        plan_doc = {
            "$schema": DRAFT,
            "type": "object",
            "properties": {"name": {"type": "string"}},
        }
        external_docs = {GATE.PLAN_SCHEMA_URI: plan_doc}

        good_doc = {
            "$schema": DRAFT,
            "type": "object",
            "$defs": {"Item/Key~1": {"type": "string"}},
            "properties": {
                "plan": {"$ref": GATE.PLAN_SCHEMA_URI},
                "item": {"$ref": "#/$defs/Item~1Key~01"},
            },
        }
        good_res = GATE.validate_schema_refs(good_doc, "forecast/compact/requestSchema", external_docs)
        self.assertEqual(good_res["errors"], [])
        self.assertEqual(good_res["internal_refs"], 1)
        self.assertEqual(good_res["external_refs"], 1)

        dangling_urn = deepcopy(good_doc)
        dangling_urn["properties"]["plan"]["$ref"] = "urn:planfi:schema:nonexistent:result#/items"
        res_urn = GATE.validate_schema_refs(dangling_urn, "forecast/compact/requestSchema", external_docs)
        self.assertTrue(any("dangling external $ref" in e for e in res_urn["errors"]), res_urn["errors"])

        dangling_frag = deepcopy(good_doc)
        dangling_frag["properties"]["plan"]["$ref"] = GATE.PLAN_SCHEMA_URI + "#/properties/doesNotExist"
        res_frag = GATE.validate_schema_refs(dangling_frag, "forecast/compact/requestSchema", external_docs)
        self.assertTrue(any("dangling external $ref" in e for e in res_frag["errors"]), res_frag["errors"])

        bad_pointer = deepcopy(good_doc)
        bad_pointer["properties"]["item"]["$ref"] = "#/$defs/bad~2escape"
        res_ptr = GATE.validate_schema_refs(bad_pointer, "forecast/compact/requestSchema", external_docs)
        self.assertTrue(any("invalid RFC 6901 escape" in e for e in res_ptr["errors"]), res_ptr["errors"])

        bad_scheme = deepcopy(good_doc)
        bad_scheme["properties"]["plan"]["$ref"] = "https://example.com/schema.json"
        res_scheme = GATE.validate_schema_refs(bad_scheme, "forecast/compact/requestSchema", external_docs)
        self.assertTrue(any("unsupported URI scheme" in e for e in res_scheme["errors"]), res_scheme["errors"])

    # (2) Compact > full inversion and plan-inlining bloat
    def test_2_bloat_compact_gt_full_and_plan_inlining_rejected(self):
        small = {"$schema": DRAFT, "type": "object", "properties": {"a": {"type": "string"}}}
        big = {
            "$schema": DRAFT,
            "type": "object",
            "properties": {f"field_{i}": {"type": "string", "description": "x" * 120} for i in range(40)},
        }
        # Baseline valid
        _, errs = GATE.validate_bloat_guardrails("demo-op", big, small, small, small)
        self.assertEqual(errs, [])

        # Compact > full inversion
        _, inv_errs = GATE.validate_bloat_guardrails("demo-op", small, small, big, small)
        self.assertTrue(any("compact" in e and "> full" in e for e in inv_errs), inv_errs)

        # Plan-ref compact where Plan is inlined (full <= compact * 2 and/or compact > 15_000B)
        plan_compact_bloated = {
            "$schema": DRAFT,
            "type": "object",
            "properties": {
                "plan": {"$ref": GATE.PLAN_SCHEMA_URI},
                "inlined": {"type": "string", "description": "p" * 16_000},
            },
        }
        plan_full_only_slightly_bigger = {
            "$schema": DRAFT,
            "type": "object",
            "properties": {
                "plan": {"type": "object", "description": "p" * 17_000},
            },
        }
        _, plan_errs = GATE.validate_bloat_guardrails(
            "forecast", plan_full_only_slightly_bigger, small, plan_compact_bloated, small
        )
        self.assertTrue(any("plan-ref compact total" in e for e in plan_errs), plan_errs)
        self.assertTrue(any("must exceed 2x compact total" in e for e in plan_errs), plan_errs)

    # (3) Corrupted USD subcent acceptance, UnitPrice pattern loss, or broken Observation[T]/CurrencyValue oneOf
    def test_3_wire_money_and_union_invariants_rejected(self):
        baseline = make_valid_wire_schemas()
        self.assertEqual(GATE.validate_wire_money_and_unions(baseline), [])

        # Corrupted USD accepting subcent (e.g. [0-9]{1,3})
        bad_usd = deepcopy(baseline)
        bad_usd["set-opening-cash"]["requestSchema"]["properties"]["amount"]["properties"]["amount"][
            "pattern"
        ] = r"^-?(0|[1-9][0-9]*)(\.[0-9]{1,3})?$"
        usd_errs = GATE.validate_wire_money_and_unions(bad_usd)
        self.assertTrue(any("USD" in e and "pattern" in e for e in usd_errs), usd_errs)

        # UnitPrice pattern loss
        bad_up = deepcopy(baseline)
        del bad_up["save-quotes"]["requestSchema"]["properties"]["items"]["items"]["properties"]["price"][
            "properties"
        ]["amount"]["pattern"]
        up_errs = GATE.validate_wire_money_and_unions(bad_up)
        self.assertTrue(any("UnitPrice" in e and "pattern" in e for e in up_errs), up_errs)

        # Broken Observation[T] oneOf (unknown branch allows value)
        bad_obs = deepcopy(baseline)
        bad_obs["budget-records"]["resultSchema"]["properties"]["openingCash"]["oneOf"][0]["properties"][
            "value"
        ] = {"type": "object"}
        obs_errs = GATE.validate_wire_money_and_unions(bad_obs)
        self.assertTrue(any("Observation[T]" in e and "unknown" in e for e in obs_errs), obs_errs)

        # Broken CurrencyValue oneOf (unknown branch drops required reason)
        bad_cv = deepcopy(baseline)
        bad_cv["household-currency-report"]["resultSchema"]["properties"]["netWorth"]["oneOf"][1][
            "required"
        ] = ["status"]
        cv_errs = GATE.validate_wire_money_and_unions(bad_cv)
        self.assertTrue(any("CurrencyValue" in e and "reason" in e for e in cv_errs), cv_errs)

    # (4) Duplicate top-level TS declaration or unbalanced braces
    def test_4_typescript_duplicate_and_unbalanced_rejected(self):
        valid_ts = make_valid_ts_bundle()
        self.assertEqual(
            GATE.validate_typescript_bundle(
                valid_ts, ["list-quotes", "save-quotes"], "-domain quotes", expect_plan=False
            ),
            [],
        )

        dup_ts = valid_ts + '\nexport type ListQuotesRequest = { "symbol"?: string };\n'
        dup_errs = GATE.validate_typescript_bundle(
            dup_ts, ["list-quotes", "save-quotes"], "-domain quotes", expect_plan=False
        )
        self.assertTrue(any("duplicate top-level declaration 'ListQuotesRequest'" in e for e in dup_errs), dup_errs)

        unbalanced_ts = valid_ts + "\nexport type Broken = { \"a\": string;\n"
        unb_errs = GATE.validate_typescript_bundle(
            unbalanced_ts, ["list-quotes", "save-quotes"], "-domain quotes", expect_plan=False
        )
        self.assertTrue(any("unclosed delimiter '{'" in e for e in unb_errs), unb_errs)

    # (5) Duplicate Python top-level symbol or syntax error
    def test_5_python_duplicate_and_syntax_error_rejected(self):
        valid_py = make_valid_py_bundle()
        self.assertEqual(
            GATE.validate_python_bundle(
                valid_py,
                ["list-quotes", "save-quotes"],
                "-domain quotes",
                expect_plan=False,
                expect_currency_amount=False,
            ),
            [],
        )

        dup_py = valid_py + "\nclass USD(TypedDict):\n    currency: Literal['USD']\n    amount: str\n"
        dup_errs = GATE.validate_python_bundle(
            dup_py,
            ["list-quotes", "save-quotes"],
            "-domain quotes",
            expect_plan=False,
            expect_currency_amount=False,
        )
        self.assertTrue(any("duplicate top-level Python symbol 'USD'" in e for e in dup_errs), dup_errs)

        syntax_py = valid_py + "\nclass Broken(\n"
        syn_errs = GATE.validate_python_bundle(
            syntax_py,
            ["list-quotes", "save-quotes"],
            "-domain quotes",
            expect_plan=False,
            expect_currency_amount=False,
        )
        self.assertTrue(any("SyntaxError" in e for e in syn_errs), syn_errs)

    # (6) Missing jsonschema when --require-jsonschema is passed
    def test_6_missing_jsonschema_under_require_flag_rejected(self):
        real_import = __import__

        def block_jsonschema(name, *args, **kwargs):
            if name in ("jsonschema", "referencing") or name.startswith(("jsonschema.", "referencing.")):
                raise ImportError(f"blocked {name} for negative control")
            return real_import(name, *args, **kwargs)

        with mock.patch("builtins.__import__", side_effect=block_jsonschema):
            # Without --require-jsonschema: returns None cleanly (skip notice mode)
            self.assertIsNone(GATE.load_jsonschema_support(require_jsonschema=False))
            # With --require-jsonschema: raises GateError
            with self.assertRaises(GATE.GateError) as ctx:
                GATE.load_jsonschema_support(require_jsonschema=True)
            self.assertIn("--require-jsonschema", str(ctx.exception))


if __name__ == "__main__":
    suite = unittest.defaultTestLoader.loadTestsFromTestCase(TestSchemaCodegenNegativeControls)
    result = unittest.TextTestRunner(verbosity=2).run(suite)
    sys.exit(0 if result.wasSuccessful() else 1)
