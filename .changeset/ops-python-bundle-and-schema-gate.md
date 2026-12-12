---
"planfi-cli": minor
---

Add bundled Python operation codegen (`planfi ops python -all` and `planfi ops python -domain DOMAIN`), wire deterministic Draft 2020-12 schema and TypeScript/Python codegen parity verification (`scripts/test-schema-codegen.py` and `scripts/check-schema-codegen.py --require-jsonschema`) into CI and RC evidence gates, and update offline integration and operations guides.

Calculation impact: None — read-only codegen bundling and automated schema/codegen verification only.
