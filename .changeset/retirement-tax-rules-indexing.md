---
"planfi-cli": patch
---

Add checked integer-cent retirement tax, Social Security, Medicare IRMAA, and ACA Marketplace rule resolvers (`internal/specialist/retirement_tax_rules.go`) backed by embedded `tax-rules-2026.json` (`rulesVersion: "2026.7"`) and `internal/specialist/healthcare_bridge.go` helpers for multi-year 2026+ retirement strategy projections (slice 1 of #452 / #471).

Calculation impact: Purely additive internal rule resolvers in `internal/specialist`; zero changes to existing `ops forecast`, `compare-roth-conversions`, `compare-rmd-schedule`, `compare-social-security-claiming`, or any existing CLI/Go calculation results. Automated parity tests verify 2026 outputs match existing `household_rmd.go`, `medicare.go`, `marketplace.go`, and `social_security_tax.go` to the exact cent. The minor changeset for the public `compare-retirement-strategy` operation is owned by follow-up slice #475.
