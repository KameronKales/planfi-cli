---
"planfi-cli": minor
---

Wire `social_security` and `education_529` into `Household.OpportunityBrief` (`ops household-opportunity-brief`) inside the single `h.db.View` snapshot transaction, eliminating all `not_connected` / `storage_linkage_pending` placeholders and surfacing optimal Social Security claiming PV uplift and SECURE 2.0 529-to-Roth rollover net advantage with exact cent parity to `compare-social-security-claiming` and `compare-529-funding`.

Calculation impact: Replaces `not_connected` placeholders for `social_security` and `education_529` with live evaluations when configured (or `insufficient_input` with `not_configured` when omitted); existing sections and calculations are unchanged.
