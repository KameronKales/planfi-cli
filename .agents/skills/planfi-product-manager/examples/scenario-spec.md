# Show an integrator which saved scenario assumptions changed

**Proposed implementation spec · SC-1 · ready for engineering estimation.** Input is the [standalone research brief](../../planfi-market-research/examples/scenario-brief.md), evidence P1 and B1. The observed financial results below come from the [funding probe](../../planfi-financial-specialist/scripts/check_funding.py). The proposed operation is a worked handoff for a future ticket.

## Decision and scope

A developer can already report that a retiree met their spending target in one alternative. To name the assumptions that changed, the developer currently fetches two plans separately and implements a diff. Success for this slice is one read-only request that identifies both saved revisions and every changed stored plan field in a deterministic order. Keep the existing outcome comparison as the way to see financial effects. Multiple edits can interact, so dollar attribution to individual edits is out of scope.

Compare the canonical stored plan exposed by `GetScenario` in both records. Return each side's Budget cash selector as metadata so callers can distinguish linked cash from an independently saved assumption. Live balances, quotes, history, forecast results and revision history are outside the diff. A link can affect a projection even when the stored assumptions match. Label the output “saved assumptions” wherever shown.

## Proposed public contract

Add `(*planning.Household).CompareScenarioAssumptions(ctx, baseline, alternative string)` returning a typed result and error. Expose it as `planfi --json ops compare-scenario-assumptions` with request `{"baseline":"base","alternative":"exact"}`. Read both records in one household view. Each side carries scenario ID, revision and the existing optional budgetCashSource. Both IDs can name the same record. Archived records remain readable, consistent with `GetScenario`.

For a baseline at revision 1 and edited fork at revision 2, return the following result inside the normal success envelope.

```json
{
  "baseline": {"scenario": "base", "revision": 1},
  "alternative": {"scenario": "exact", "revision": 2},
  "changes": [{
    "path": "stocks.initialValue",
    "baseline": {"currency": "USD", "amount": "149.99"},
    "alternative": {"currency": "USD", "amount": "150.00"}
  }]
}
```

Use dotted PlanFi field paths. Compare canonical object members recursively, treating money objects and arrays as whole values. An added or removed subtree yields one entry at its first missing path. Omit the side's value member when absent. Preserve present zero, false, and empty values supported by the canonical plan. Return changes in ascending path order, including an empty array for equality. Arrays preserve element order. Calendar dates and rates keep their public encodings. No household writes or schema migration are required.

## Acceptance and verification

| ID | Setup and action | Expected result and test |
| --- | --- | --- |
| AC1 | Reuse the probe's baseline and exact fork. Call the proposed operation and existing one-month outcome comparison through Go and CLI. | Exactly one change and the revisions shown above. $1,800 / 12 = $150 due. Baseline funds $149.99, alternative funds $150, both close at zero. Unmet difference is −$0.01. Check the typed values and CLI envelope in planning and CLI contract tests. |
| AC2 | Change opening stock to $200.03 and repeat. Then compare a scenario to itself. | $150 funded and $50.03 closing in the higher-balance case. The input diff reports $200.03. Self-comparison returns matching revisions and `changes: []`. Repeated reads leave revisions and balances intact. |
| AC3 | Supply a present optional zero against an omitted numeric plan field supported by the schema. Change an ordered array and another property in the same edit fixture. Reverse the two scenario IDs. | Distinguish absence and zero, emit the array once, preserve stable path order and swap side values on reversal. Test with public serialized plans. |
| AC4 | Compare an archived record, a missing ID, a blank ID and a scenario with linked Budget cash. Exercise the read while a scenario revision changes. | Archived record reads successfully. Missing ID returns `not_found`, blank ID `invalid_input`. Each revision matches the fields from the same snapshot. Return the cash selector and stored independent cash. Changing the live Budget balance alone leaves the plan diff unchanged. No error path writes state. |

## Engineering handoff

1. Start with a failing AC1 in `cli/scenarios_test.go` using the existing create/fork/edit workflow. In `planning/scenarios.go` reuse stored-plan decoding and read both records in one transaction. Inspect the existing path comparison in `internal/invest/review_changes.go` for reusable traversal and preserve its current review behavior.
2. Expose the Go result through `cli/ops.go` and register request/result schema and a fixture in `cli/ops_schema.go` and `cli/ops_schema_test.go`. Add the property, reversal and store tests for AC2–AC4. Use the [typed operation skill](../../planfi-typed-operation/SKILL.md).
3. Extend the [saved scenario guide](../../../../docs/scenario-workflow.md) with both commands and a runnable synthetic example. Add any distributable example to the source manifest. For the future feature, apply the release guide's compatibility rules and explain the new read-only surface in its changeset. Check the companion integration guide before advertising availability.
4. Run the new focused tests, `go test ./...`, and the existing conformance, negative control and peer checks in [ship work](../../planfi-ship-work/SKILL.md). Re-run the financial probe to protect existing outcome semantics. Map AC1–AC4 to the resulting tests in the implementation PR.

**Product assumption.** A diff of stored inputs is valuable even when the caller obtains financial outcomes in a separate operation. Those two requests may see different revisions. The product owner can test the assumption with the integrator exercise in SC-1 before prioritizing a combined report. The implementation spec does not promise an atomic read across those requests.
