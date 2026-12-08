---
name: planfi-product-manager
description: Write a detailed PlanFi product specification from a research brief, ticket, or direct feature request. Use when an implementation agent needs public contracts, financial acceptance criteria, verification steps and a scoped delivery plan.
---

# Specify one shippable outcome

Read the selected opportunity ID and its evidence or start from the caller's direct request. Restate the user, decision, current workflow, friction and desired outcome. Inspect the current public contract and nearby tickets before proposing an interface. Preserve source links and uncertainty. A spec can be delivered in the response. Use the repository's ticket and branch workflow when implementation is requested.

Write the spec so an agent with the checkout can take it up without the original conversation.

| Section | What the implementer needs |
| --- | --- |
| Problem and success | Actor, decision, observed baseline, workaround, evidence ID, success measure and a reason to build or defer. |
| Scope and contract | Smallest usable vertical slice and exclusions. Every `stage:ready` ticket must deliver a complete, working, independently shippable capability on `main` (Go engine + CLI/ops contract + tests + in-repo docs + Changeset)—never non-functional horizontal layers. Give the exact CLI/Go or other affected entry points, synthetic input, resulting fields, units, ordering and errors. Describe compatibility for existing callers and saved households. |
| Single-repo boundary | Keep each factory ticket to one repository and one primary toolchain (target ~150–400 LOC as a heuristic, not a hard correctness constraint). Do not require companion `holdequity/planfi-app` builds (`npm ci`) or heavy third-party Python package installs (`pip install` of wheels like `owlplanner`, `pyarrow`, `scipy`) inside a `planfi-cli` implementation ticket. List companion website updates, heavy external peer benchmarks, and additive v2 extensions under **Follow-up Tickets** so they are filed as tracked GitHub issues (`Follows KameronKales/planfi-cli#<PR>`) after the core vertical slice lands. |
| Scope assessment | Classify every specification as `single-slice` or `multi-slice-capability` and embed a structured `<!-- planfi-scope-assessment: {...} -->` estimate covering complexity, estimated LOC, affected domains, new/modified public contracts, financial correctness risk, integration points, testing requirements, external dependencies, and prior scope timeouts. Route `single-slice` specs directly to `stage:ready`; route `multi-slice-capability` specs (`type:capability` + `stage:decompose`) to [capability decomposition](../planfi-capability-decomposer/SKILL.md) without forcing an unsafe cut. |
| Financial semantics | State the controlling rule, household instruction or model assumption. Request a [financial review](../planfi-financial-specialist/SKILL.md) for any claim that can change a household answer. Carry its independent expectations, boundaries and unresolved elections into the spec. |
| Acceptance | Number the criteria. For each, give setup, action, observable result and a test or command. Cover the normal case, a neighboring input, and relevant empty, invalid or missing values. For stored operations specify read/write effects, consistency and retry behavior. |
| Implementation handoff | Name the owning packages, existing contracts to reuse, test locations, dependencies and execution order. Use the [typed operation workflow](../planfi-typed-operation/SKILL.md) for public operations. Identify affected offline guides, example, release note, website and rollout or migration needs. |
| Readiness | Separate confirmed decisions from assumptions. State a product choice for reversible details. Assign an owner and next evidence for any blocking question. Mark ready only when a builder can distinguish a passing implementation from a plausible wrong one. |

Finish with the first implementation step and map each acceptance criterion to evidence the [shipping workflow](../planfi-ship-work/SKILL.md) can put in the PR. Keep proposed behavior and current observations clearly labeled. When interaction design is requested, pass the completed PRD to the [financial UX designer](../planfi-financial-ux-designer/SKILL.md) with its acceptance IDs intact. See the [worked implementation handoff](examples/scenario-spec.md) from a [market research brief](../planfi-market-research/examples/scenario-brief.md).
