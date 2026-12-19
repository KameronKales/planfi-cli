---
"planfi-cli": minor
---

Add validated C6 `DecisionRecord/v1`, `ExceptionState/v1`, and 4-kind `DecisionVerificationRule` / `VerifyDecisionExecution/v1` Go domain contracts (`DecisionRecordSchemaVersion`, `ExceptionStateSchemaVersion`, `DecisionStatus`, 13-enum `DecisionCategory`, `DecisionAlternative`, `DecisionVerificationRuleKind`, `DecisionVerificationMatchMode`, `DecisionVerificationRule`, `DecisionRecord`, `Save/Get/List/ArchiveDecisionRecordRequest`, `PaycheckVerificationObservation`, `VerifyDecisionExecutionRequest`, `DecisionVerificationStatus`, `DecisionVerificationEvidence`, `DecisionVerificationItem`, `DecisionVerificationSummary`, `VerifyDecisionExecutionResult`, `ExceptionStatus`, `ExceptionState`, and `Save/Get/List/ArchiveExceptionStateRequest`) with strict `contractjson.Object` decoding, exact-cent tolerance bounds, lifecycle and `snoozedUntil` invariants, canonical `OpportunityItem.ID` fingerprint validation, and offline `ValidateNoSecretMaterial` secret rejection (`#893`, slice of `#777`).

Calculation impact: None. These additive Go domain contracts and input validators do not alter any existing financial calculation, tax/RMD formula, storage schema, or CLI operation.
