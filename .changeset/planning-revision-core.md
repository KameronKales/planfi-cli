---
"planfi-cli": patch
---

Introduce the public `planning.Revision` (`type Revision string`) wire token with canonical JSON string serialization, pre-`v1.0.0` legacy non-negative integer request decoding, strict invalid-input rejection, and counter validation helpers, map `planning.Revision` to JSON Schema `{"type": "string"}` in `cli/ops_schema.go`, and migrate all 26 string-backed public revision fields and `Household` string-revision methods.

Calculation impact: None. Zero financial calculation formulas, tax brackets, RMD tables, withdrawal rules, rounding rules, or market history series change. All 26 migrated string-backed revision fields preserve identical JSON string wire output and JSON Schema `"type": "string"`. All 725 decision conformance cases and peer benchmarks pass unchanged.
