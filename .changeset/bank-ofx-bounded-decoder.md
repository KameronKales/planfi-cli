---
"planfi-cli": patch
---

Harden bank (`preview-bank-statement`, `import-bank-statement`) and brokerage (`preview-brokerage-statement`, `import-brokerage-statement`) OFX/QFX parsers with shared bounded XML decoding (`prepareOFXBody` and `decodeBoundedOFX`): enforce 4 MiB byte cap, valid UTF-8 without NUL bytes, optional UTF-8 BOM stripping, max XML depth 32, max 200,000 XML nodes, max 10,000 `STMTTRN` transactions, trailing-content rejection, and rejection of `<!DOCTYPE` / `<!ENTITY` XML directives across prologues and document bodies with `/statement` invalid-input errors.

Calculation impact: None (no financial calculation changes; valid OFX 1.x SGML and OFX 2.x XML bank, credit-card, and brokerage statements produce identical transactions, non-round cent balances, and decision conformance outputs across all 723 passing cases).
