---
"planfi-cli": patch
---

Add two read-only offline discovery tools to `planfi mcp`: `planfi_ops_sample` (returns the canonical synthetic request JSON sample for any registered operation, matching `planfi ops sample NAME`) and `planfi_guide` (lists and reads embedded offline Markdown guides and worked CLI walkthroughs via new `docs.List` and `docs.Read` helpers). Both tools work in default read-only mode without `--db` or `--allow-writes`.

Calculation impact: None. Both tools serve static embedded documentation and synthetic operation examples without modifying any financial formulas, tax rules, or household data.
