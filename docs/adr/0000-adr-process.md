# ADR-0000: Adopt Durable Architecture Decision Records and Principal Architect Review

- **ADR-ID:** `ADR-0000`
- **Status:** `Accepted`
- **Date:** `2026-12-23`
- **Related Issues:** `#1032, #1031`
- **Affected Domains:** `docs, agent-skills, governance`
- **Supersedes:** `None`
- **Superseded By:** `None`
- **Invariants:** `INV-0000-01, INV-0000-02, INV-0000-03, INV-0000-04`

## 1. Context & Decision

At baseline `0.1.0-rc.28` (`b0387de` through `843693d`), PlanFi spans 28 Go packages, 204 registered typed operations across 16 `ops` domains, 23 ordered SQLite migrations (`internal/storage/001.sql`–`023.sql`), and 24 agent skills. While `docs/architecture-principles.md` (`#1031`) codifies PlanFi's eight agent-first architectural principles and `planfi-pr-reviewer` audits implementation diffs before merge, architectural design tradeoffs, reuse analyses, and trust-boundary assumptions previously lived transiently in closed GitHub issue comments. As demonstrated by `#779` (shipping six hardcoded `ViewScope` role presets that immediately required `#1030` to design composable visibility policies), transient discussion does not reliably prevent architectural rework or preserve canonical ownership across capabilities.

**Decision:** Adopt a durable, Git-tracked Architecture Decision Record (ADR) registry under `docs/adr/` (intentionally non-embedded in the CLI binary but shipped in release archives via `release-files.txt`), a concise offline-embedded domain ownership and trust-boundary reference at `docs/architecture-map.md` (`planfi guide architecture-map`), and a dedicated `.agents/skills/planfi-principal-architect/` skill with narrow risk-based triggers, explicit exemptions, bounded context-loading rules, mandatory **No Change** and reuse analysis, and a deterministic `<!-- planfi-arch-review: {...} -->` review marker schema compatible with downstream gate automation (`#1033`, `#1035`, `#1036`).

## 2. Alternatives Considered (Including No Change)

| Option | Summary | Pros | Cons / Risks | Verdict |
| --- | --- | --- | --- | --- |
| **Option A: No Change** | Keep architectural tradeoffs in issue comments and rely on `planfi-product-manager`, `planfi-api-gardener`, and `planfi-pr-reviewer`. | Zero new files, zero new skill maintenance. | Architectural decisions stay ephemeral; PM cannot independently review its own designs; API gardener runs post-hoc after contracts ship; no stable invariant IDs or consolidated trust-boundary reference exist for `#1033`–`#1036`. | Reject |
| **Option B: Extend Existing Primitive** | Fold pre-build architecture review and ADR stewardship into `planfi-product-manager` or `planfi-api-gardener`. | No additional skill directory. | Blurs separation of concerns: `planfi-product-manager` authors PRDs and cannot serve as an independent architectural challenger; `planfi-api-gardener` performs periodic post-hoc sprawl audits on `main`, not pre-decomposition design gating. | Reject |
| **Option C: Dedicated Principal Architect Skill + Durable `docs/adr/` + Embedded `docs/architecture-map.md`** | Add `planfi-principal-architect` skill, non-embedded `docs/adr/` registry/template/`ADR-0000`, and offline-embedded `docs/architecture-map.md`. | Clean separation of roles; reuses `docs/guides.go` embedding for the compact map while keeping historical ADRs out of binary size; establishes deterministic metadata and `INV-NNNN-XX` contracts for `#1033`, `#1035`, and `#1036`; zero runtime math or schema risk. | Adds one skill and governance docs that must be kept accurate as domains evolve. | Accept |
| **Option D: Bundle K3s Controller Gate & CI Architecture Checks into `#1032`** | Implement the skill, ADR registry, `cmd/factory-control` digest-bound approval gate, CI AST checks, and `home-assistant-k3s/factory` controller changes together. | Fewer separate tickets. | Violates single-repo boundaries (`planfi-cli` vs. `home-assistant-k3s/factory`), creates a multi-surface high-risk PR, and blocks `#1034`–`#1036` while waiting on cross-repo controller rollout. | Reject |

## 3. Reuse & Canonical Ownership Analysis

This decision reuses existing PlanFi infrastructure without inventing parallel loaders, custom registries, or runtime packages:
- **Offline guide embedding (`docs/guides.go`):** Placing the domain map and trust boundaries at `docs/architecture-map.md` reuses `//go:embed *.md walkthroughs/*.md`, `docs.List`, `docs.Read`, `docs.Search`, `docs.Show`, and `docs.ShowJSON` with zero changes to `docs/guides.go` or `cli/guide.go`.
- **Non-embedded archive distribution (`scripts/package-release.py` + `release-files.txt`):** `docs/adr/*.md` stays outside `docs/guides.go`'s embed glob while `package-release.py` already packages `(source / "docs").rglob("*.md")` from the `release-files.txt` allowlist.
- **Existing validation tooling:** Reuses `npm run lint:agents` (`agnix --strict --ignore-inline-suppressions`), `internal/factorycontrol/agents_context_test.go` (`TestNestedAgentsContextBudgetAndPrivacy`), and `scripts/pre-push-check.sh`.
- **Canonical ownership:** Governance docs live in `docs/` and `docs/adr/`; agent workflow skills live in `.agents/skills/`; zero production engine packages (`planning/`, `internal/budget/`, `internal/invest/`, `internal/specialist/`, `internal/storage/`) are modified.

## 4. Downstream Use Cases

1. **Autonomous factory agents (research, PM, architect, decomposer, verifier, PR reviewer):** Read `docs/architecture-map.md` and `docs/adr/README.md` inside a bounded context budget to verify canonical package ownership, check active invariants (`INV-NNNN-XX`), and produce deterministic `planfi-arch-review` markers before decomposition.
2. **Human maintainers:** Inspect a single version-controlled ADR per high-risk architectural choice—including rejected alternatives and reconsideration triggers—without excavating multi-comment issue threads.
3. **Downstream application, MCP, and SDK integrators:** Run `planfi guide architecture-map` or `planfi --json guide architecture-map` offline from any installed binary to verify domain ownership and security/trust boundaries (such as `ViewScope` redaction vs. authorization and `planfi mcp` read-only defaults) without opening a household database.
4. **Downstream factory automation (`#1033`, `#1035`, `#1036`):** Parse the locked 8-key ADR metadata header, `INV-NNNN-XX` invariant table, and `<!-- planfi-arch-review: {...} -->` JSON marker without format churn.

## 5. Compatibility & Migration Impact

- **Additive & 100% backward compatible:** `planfi guide` / `planfi --json guide` adds one topic (`architecture-map`, title `"PlanFi Domain Map and Trust Boundaries"`). Existing guide topics, `apiVersion: 1` envelopes, all 204 `ops` JSON Schemas, Go `planning` package signatures, SQLite/PostgreSQL storage schemas (`001.sql`–`023.sql`), and replayable forecast/review receipts are completely unchanged.
- **Cross-platform:** All Markdown and YAML files use UTF-8 without BOM and LF line endings; zero POSIX-only shell assumptions are added to Go tests.
- **Zero migration required:** Existing household databases and downstream integrations require no migration or configuration changes.

## 6. Security & Trust Boundaries

- **Honest enforcement boundary:** `ADR-0000`, `docs/adr/`, and `planfi-principal-architect` define review rubrics, schemas, and documentation conventions only. **Prompt-only guidance is not automated enforcement.** Automated digest-bound pre-decomposition gating and independent reviewer checks are enforced separately in `#1033` (and `#1038`), capability-completion invariant verification in `#1035`, and CI regression checks in `#1036`.
- **Fidelity to code-verified trust boundaries:** `docs/architecture-map.md` documents—and never weakens—existing code boundaries in `planning/view_scope.go` (`ViewScopeAuthorizationBoundaryNotice` and zero-existence-oracle), `cli/mcp.go` (read-only default `mode=ro` and `stage-change-proposal` staging fence), `household/store.go` (transactional `View`/`Update` and `ValidateKey`/`ValidateScan`), `internal/contractjson/` + `internal/validation/`, and `internal/factorycontrol/` (untrusted-actor and fork-PR isolation).
- **Privacy & repo hygiene:** All new documentation and skill files contain zero private hostnames, RFC 1918 IPs, credentials, local user home paths, or real household data, verified by `TestNestedAgentsContextBudgetAndPrivacy` and `scripts/pre-push-check.sh`.

## 7. Explicit Invariants

| ID | Statement | Enforcement | Verification |
| --- | --- | --- | --- |
| `INV-0000-01` | Every ADR uses a unique zero-padded `ADR-NNNN` filename/ID, includes all 8 canonical metadata keys in order and all 9 required sections (including **Option A: No Change**), and is indexed in `docs/adr/README.md`. | `review` | Inspect `docs/adr/TEMPLATE.md`, `docs/adr/README.md`, and `docs/adr/0000-adr-process.md` (automated parser check tracked in `#1033`/`#1036`). |
| `INV-0000-02` | Accepted ADRs are immutable in intent; material changes supersede via a new ADR linking `Supersedes` and `Superseded By` and updating `docs/adr/README.md`. | `review` | Diff inspection of `docs/adr/*.md` during `planfi-pr-reviewer` review (digest-bound verification tracked in `#1033`/`#1035`). |
| `INV-0000-03` | Every ADR invariant carries a stable `INV-NNNN-XX` ID and explicit enforcement classification (`test`, `schema`, `code`, or `review`); prompt-only guidance is never labeled as automated enforcement. | `review` | Inspect `docs/adr/*.md` Section 7 tables and `.agents/skills/planfi-principal-architect/SKILL.md`; `npm run lint:agents`. |
| `INV-0000-04` | No ADR may weaken financial correctness invariants (`planning.USD`, `planning.CurrencyAmount`, `Observation[T]` known-zero vs. unknown completeness, statutory derivations) or security trust boundaries (read-only projection != authentication/authorization, MCP read-only default) without explicit maintainer approval (`needs-human`). | `test` | `go test ./docs ./cli ./internal/factorycontrol -count=1`, `planfi ops example \| planfi --json ops forecast`, plus the decision conformance suite (`examples/financial-cases/check_conformance.py`) and negative-control gate (`scripts/test-conformance-gate.py`). |

## 8. Rejected Alternatives

- **Option A (No Change):** Rejected because ephemeral issue-comment rationale failed to prevent hardcoded role presets (`#779` -> `#1030`), left downstream integrators without a single offline trust-boundary map, and provided no stable ADR/invariant schema for `#1033`–`#1036`.
- **Option B (Fold into `planfi-product-manager` or `planfi-api-gardener`):** Rejected because PRD authors cannot serve as independent architectural reviewers, and post-hoc API gardening runs after public contracts and migrations have already shipped.
- **Option D (Bundle K3s controller and CI gates in `#1032`):** Rejected because PlanFi's single-repo boundary keeps live controller scheduling in `KameronKales/home-assistant-k3s/factory` (`#1033`, `#1038`) and separates CI architecture regression tooling (`#1036`) so foundational ADR contracts can ship cleanly without cross-repo coupling.

## 9. Reconsideration Triggers

Revisit and supersede `ADR-0000` if any of the following observable conditions occur:
1. `#1033`, `#1035`, or `#1036` requires additional machine-parseable ADR metadata fields or structured YAML frontmatter beyond the locked 8-key header and `INV-NNNN-XX` table.
2. The number of accepted ADRs in `docs/adr/` exceeds 50 and domain-filtered lookup requires a generated index or CLI subcommand beyond `docs/adr/README.md`.
3. Measured architectural review overhead (`#1037`) shows mandatory triggers firing on low-risk routine changes, requiring narrowing of the trigger matrix or expanding explicit exemptions.
4. PlanFi changes its offline documentation distribution model such that `docs/adr/` needs selective binary embedding or external archival outside release tarballs.
