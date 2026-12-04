# Compare saved assumptions

**Implementation handoff for SC-1.** An app developer wants to show a retiree which saved input differs between two scenarios. Success is identifying the edited assumption, its direction and the revisions in one read. The [product PRD](../../planfi-product-manager/examples/scenario-spec.md) defines the proposed read-only interface. The display below is a reference for an integrator consuming that interface.

## Primary interaction

The caller already has two scenario IDs. For baseline `base` and alternative `exact`, send `{"baseline":"base","alternative":"exact"}` to the proposed `planfi --json ops compare-scenario-assumptions`. On success, read the envelope's `result`. Here is the reference readout for AC1.

```text
Saved assumptions
Baseline       base  · revision 1
Alternative    exact · revision 2

Assumption                 Baseline       Alternative
Opening stock balance       $149.99           $150.00
stocks.initialValue
```

Read the baseline first. Bind each scenario label and revision to the corresponding returned side. Render one row per `changes[]` entry in the returned path order. For `stocks.initialValue`, display the friendly label above its exact path. For an unfamiliar path, use the path itself. Format these USD amounts from their exact decimal strings. Keep other currencies explicit, rates in their documented units and arrays in stored order. An omitted side reads “Not set”. A present USD zero reads “$0.00”.

On a narrow display, stack the assumption name and path above two labeled values, baseline then alternative. Use table headers on wide screens and explicitly associated labels in the stacked view. In an interactive host, changing either selection triggers a fresh read. Keep keyboard focus on that selector and announce “1 changed assumption” when the result arrives. Accept only the response for the current pair.

## States and recovery

| Trigger | What the caller shows or does |
| --- | --- |
| A new comparison is pending | Show “Comparing saved assumptions…” in the result area. Clear the previous pair's rows. |
| Success with zero changes | Keep the returned IDs and revisions. Show “Saved assumptions match.” A linked Budget cash selector still appears next to its scenario when supplied. |
| Linked Budget cash | Show “Budget cash source” with the returned selector beside that side's revision. The rows below compare stored plan values. A change to live cash alone leaves the rows intact. |
| Unknown ID (`not_found`) | Show “Scenario unavailable. Choose another saved scenario.” Keep the selections editable. An archived but readable ID still renders normally. |
| Blank ID (`invalid_input`) | Prompt “Choose both scenarios.” Associate the message with the empty selector. Preserve the valid selection. |
| A read fails in transit | Show “Couldn’t load saved assumptions” and offer “Retry” for the same pair. Every comparison and retry is read-only. |

The existing `compare-scenarios` operation supplies projected outcomes for a chosen horizon. If the caller also displays those outcomes, give them a separate heading and horizon. A later outcome read may observe a different revision. The design makes no per-edit attribution or promise of a shared snapshot across requests.

## Builder verification

| PRD | Fixture and observable check |
| --- | --- |
| AC1 | Render the PRD's proposed success envelope. Compare the readout with the wireframe, including the one-cent difference and both revisions. Separately run the [funding probe](../../planfi-financial-specialist/scripts/check_funding.py) against the existing outcome operation. In month one, both scenarios close at $0.00 and baseline has $0.01 unmet. |
| AC2 | Substitute the PRD's surplus fork. The alternative input reads $200.03. The projected closing amount belongs to the outcome report and is $50.03. Compare a scenario to itself and verify the match message, matching revisions and unchanged records after retry. |
| AC3 | Render the PRD's omitted-versus-zero fixture in both directions. “Not set” and the formatted zero swap sides. Assert stable row order and one row for an ordered array. |
| AC4 | Exercise the archived, missing and blank IDs and the linked cash case against the state table. In the contract test, change a revision during the read and assert each returned revision describes its own fields. Render metadata and rows from that same response. Confirm every error path leaves the records intact. |

**First slice.** Start with the PRD's AC1 fixture and the CLI contract test in `cli/scenarios_test.go`. An integrator can build the readout against that fixture while the proposed operation is being implemented. Switch to a live read after the catalog exposes the operation and its schemas match the fixture.
