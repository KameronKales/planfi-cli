---
name: planfi-schema-codegen-check
description: Verify that PlanFi's Draft 2020-12 JSON Schemas from ops schema validate live responses and generate clean client types in TypeScript, Python and Go. Use when adding or modifying typed operations, changing money or Observation types, or preparing a release.
---

# Verify JSON Schema and cross-language client compatibility

Downstream applications in TypeScript, Python, Rust and Go rely on `planfi --json ops schema <NAME>` (full and `-compact`) plus `ops schema plan` to validate inputs and generate typed clients. Subtle schema changes can break external validators or code generators even when Go unit tests pass.

## Verification workflow

1. **Build the candidate binary** into a temporary directory and list every operation via `planfi --json ops catalog`.
2. **Validate schema structure and `$ref` resolution:**
   - Check every full `ops schema <NAME>` (`requestSchema` and `resultSchema`) against JSON Schema Draft 2020-12.
   - Check every `ops schema -compact <NAME>` and verify that every emitted `urn:planfi:schema:*` `$ref` and JSON Pointer fragment resolves cleanly against its documented target command (such as `ops schema plan`).
   - Measure full vs `-compact` byte sizes to catch accidental bloat.
3. **Test discriminated unions and wire fidelity:**
   - Verify `Observation[T]` (`{"status":"unknown"}` vs `{"status":"known","value":...}`), `USD`, `CurrencyAmount`, `UnitPrice` and `oneOf` envelopes produce unambiguous discriminated types in TypeScript and Python generators (e.g., `json-schema-to-typescript`, `datamodel-code-generator` / `pydantic`, or a Draft 2020-12 validator).
   - Run real synthetic requests through the built binary and validate the actual `result` payloads against `resultSchema` (including known `$0.00`, unknown observations and subcent unit prices).
4. **Check backward compatibility (`apiVersion: 1`):**
   - Compare exported schemas against the previous release tag when available. Flag removed fields, narrowed enums, newly required request fields or changed field types as breaking.

## Output

Report the tested binary version, total operations checked, validator/codegen tools used, any broken `$ref` or union discriminator, and any breaking diff against the prior release. File focused fix tickets with exact operation names and schema paths.
