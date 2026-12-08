---
"planfi-cli": patch
---

Add core multi-year retirement drawdown comparison engine (`planning.CompareRetirementStrategy`) with public request/result Go contracts, checked integer-cent withdrawal ordering (`taxable_first`, `pretax_first`, `pro_rata`), taxable cost-basis/LTCG stacking, IRS Pub. 590-B Table II/III RMDs, direct and PIA-based Social Security with IRC §86 taxation, explicit statutory vs projected year tags, and terminal after-tax wealth deltas (slice 2 of #452 / #472).

Calculation impact: Purely additive Go API in `planning/` (`CompareRetirementStrategy`); zero changes to existing `ops forecast`, `compare-roth-conversions`, `compare-rmd-schedule`, `compare-social-security-claiming`, or any existing CLI/Go calculation results. Conformance tests verify AC1 (withdrawal ordering, LTCG stacking, and OBBBA senior deduction phase-out), AC2 (IRC §86 50%/85% phase-in, 2029 OBBBA sunset, unindexed SS thresholds, and PIA claiming parity with `CompareSocialSecurityClaiming`), and 20-year MFJ baseline parity to the exact cent. Multi-year Roth ladders, IRMAA/ACA cliff solvers, saved household reads, and the CLI `ops compare-retirement-strategy` minor changeset are owned by follow-up slices #473, #474, and #475.
