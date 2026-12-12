---
"planfi-cli": patch
---

Add a Python SDK quickstart guide (`sdk/python/README.md`), link both TypeScript and Python SDKs from the root `README.md`, bundle `sdk/typescript/` and `sdk/python/` into offline binary release ZIPs so packaged `docs/` links resolve cleanly, and verify packaged SDK files and links in `scripts/smoke-release.py`.

Calculation impact: Documentation and release packaging only. No financial calculations or wire formats change.
