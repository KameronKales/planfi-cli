---
name: planfi-market-research
description: Research competing financial planning and budgeting workflows, compare them with PlanFi, and identify evidenced strengths, gaps, risks and opportunities. Use for standalone discovery or to supply a product manager with a specific opportunity.
---

# Compare how a household makes one decision

Accept a question, target user and competitors, or select one decision from the request and state your scope. Example prompt: `$planfi-market-research How can a retiree see what changed between two saved spending scenarios? Return the brief only.` A brief is a complete standalone result. It needs no ticket, PM step, credentials or implementation.

1. Establish the PlanFi baseline. Check the current CLI catalog or help, offline guides, normal public workflow and relevant tests. Record the revision, synthetic inputs, command, output and any workaround. Search adjacent features before declaring a gap. Distinguish the development branch from a released capability.
2. Compare the same user task across open-source and commercial products. Start with Owl for retirement decisions, Actual Budget for spending and cash, and a relevant commercial planner such as Boldin. Use a neighboring workflow when products answer different questions and explain the difference. Start with the repository's [pinned peer trials](../../../examples/benchmarks/README.md). A replay against recorded peer observations tests today's PlanFi side only.
3. Prefer a reproducible synthetic trial where available. Record version, access tier, inputs and result. For a closed product, official documentation or a vendor demo can establish a documented workflow. Cite the exact page and date inspected. Label evidence as observed, documented, inferred or unknown. If access is limited, use available sources and bound the claim. Never send household data to a peer. Check units, timing, horizon, account scope and elections before interpreting a numerical difference.
4. Write a **research brief** with the question, user, date, PlanFi revision, and a compact comparison of user steps, outputs, evidence and limits. Identify scoped strengths, gaps, opportunities and competitive risks. For each candidate give a stable ID, affected user, existing workaround, evidence references, impact, confidence and the cheapest test that could change the recommendation. Rank candidates with a reason. Say when the evidence favors keeping the current behavior.
5. If a spec is requested, pass the brief and selected opportunity ID to the [product manager](../planfi-product-manager/SKILL.md). Preserve source references, disagreements and unknowns. A peer workflow can suggest a product idea. A financial rule needs its own source and independent calculation in the [financial review](../planfi-financial-specialist/SKILL.md).

See a [completed standalone brief](examples/scenario-brief.md) and the evidence scope for a vendor-documented comparison.
