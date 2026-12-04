---
name: planfi-financial-ux-designer
description: Turn a PlanFi product PRD into financial UX designs an implementation agent can build and verify. Use for annotated wireframes, CLI interactions, financial display states, or a design handoff tied to the PRD's acceptance criteria.
---

# Design the financial decision

Take a [product manager PRD](../planfi-product-manager/SKILL.md) as a file, issue or pasted text. Return a standalone Markdown design in the response or at the requested path. A fresh agent should be able to build from the design and its linked PRD. If the PRD is missing, ask for it. If the PRD leaves a material financial decision open, design the unaffected flow and mark the affected state pending.

Read the actor, decision, scope, public contracts, financial cases, numbered acceptance criteria and unresolved elections. Inspect the target surface and its nearest existing patterns. On PlanFi integrations, check the [operation discovery and completeness walkthrough](../../../docs/integration.md) and the relevant request/result schema. Identify proposed operations explicitly. Reuse the product's terminology, components and formatting where they fit.

## Deliver the design

1. **Decision and entry point.** Cite the PRD and identify who arrives, what they already know, the decision they need to make and what successful completion looks like. Stay within the requested surface. For a programmatic contract, design the caller's request, response and recovery transcript. For a visual surface, show the screen and how the user reaches and leaves it.
2. **Flow and layout.** Draw the primary view with representative synthetic values. Use an annotated wireframe, mockup or terminal transcript with final labels and actions. Show information hierarchy, reading order and the next step. For each meaningful branch, specify the trigger, visible change and recovery. For visual layouts, show how the same information fits a narrow width, how controls work by keyboard, where focus goes and how status changes are announced.
3. **Financial meaning.** Bind each displayed amount, date, rate, status and comparison to its source field or documented rule. State units, sign direction, precision, time period and as-of date where relevant. Preserve the engine's money representation and the PRD's independently checked examples. Distinguish recorded balances from projections, missing values from known zero and partial coverage from complete totals. Explain assumptions at the decision they affect. Route unresolved calculation semantics to the [financial specialist](../planfi-financial-specialist/SKILL.md).
4. **State and interaction details.** Give exact copy and the available action for applicable loading, empty, incomplete, invalid, stale, success and failure states. Identify what survives a retry or changed selection. For writes, show the amount, accounts, timing and effect before commitment, then specify pending, confirmed and uncertain outcomes using the contract's retry rules. Convey gains, losses and errors with words or signs as well as color.
5. **Implementation handoff.** Name the surfaces, reusable components or operations, fixture inputs and dependencies. Preserve every PRD acceptance ID and map it to a design state, expected observable result and reproducible check. Link engine-only criteria to their contract tests. Mark proposed behavior, reversible design choices and blocking questions with the owner or evidence needed. Finish with the first buildable slice and what the builder should compare against the design.

Walk through the primary case, a neighboring financial boundary and one failure using the PRD's fixtures before handing off. Check that every displayed claim follows from available data and that every action has a defined outcome. For a revised PRD, retain stable criteria and call out which views, bindings and checks changed.

See the [worked scenario comparison design](examples/scenario-design.md) for the handoff from product to implementation.
