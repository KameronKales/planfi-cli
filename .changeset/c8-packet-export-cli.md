---
"planfi-cli": minor
---

Add unified C8 `PacketExport/v1` dispatcher (`planning/packet_export.go`, `(*Household).ExportPacket`) and top-level `planfi packet <spouse|continuity|ownership|cpa|estate>` CLI command (`cli/packet.go`, wired into `cli/run.go` with `planfi help packet`) supporting canonical least-privilege role defaults (`spouse->spouse`, `continuity->executor`, `ownership->estate_attorney`, `cpa->cpa`, `estate->estate_attorney`), strict RFC 6901 pointer validation (`--format svg` rejected on `spouse`/`continuity`/`cpa` at `/format`, `--tax-year` rejected on non-`cpa` at `/taxYear`, `--scenario`/`--from-date` rejected on non-`spouse`), read-only household opening (`OpenReadOnly`), embedded CSP-hardened HTML rendering with SHA-256 `PacketDigest`, atomic `0600` `--out FILE` writes refusing overwrite unless `--force`, and standard `--json` `apiVersion=1` envelopes (`#967`, slice of `#779`).

Calculation impact: None for existing operations (0-cent replay delta across Budget, Review, OpportunityBrief, CurrencyReport, OwnershipAudit, AssessHouseholdRisk, EvaluateMandate, NetWorthBridge, HouseholdDeadlines, HouseholdGraph, and Invest forecasts). `(*Household).ExportPacket` is a read-only single-snapshot dispatcher delegating to the five existing C8 packet builders without altering any financial formula.
