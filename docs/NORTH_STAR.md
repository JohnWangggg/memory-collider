# Memory Collider — North Star & Product Architecture (`v0.7`)

> **Status:** Active North Star Specification (`v0.7+`)
>
> **Companion Docs:** [`AGENTS.md`](../AGENTS.md) · [`docs/ROADMAP.md`](ROADMAP.md) · [`v0.6 Roadmap (archived)`](archive/ROADMAP-v0.6.md) · [`v0.5 Drift Audit (archived)`](archive/v0.5-drift-audit.md)

---

## 1. Positioning & Core Bet

**Memory Collider is NOT a second memory system.** From user-authorized real work materials, it finds **the one most worthwhile step to change** in the next recurring task, lets the user **try it once** (`只试这次`), and uses **actual rework reduction** to decide whether to keep it.

`v0.6.0` shipped the full graph-adapter, cross-project synthesis, benchmark retro, Subgraph OKF, value-eval, and three-way evolution engine. `v0.7` confronts the real competitive and adoption reality:

1. **Upstream Overlap Is Already Live**
   - **Nowledge Mem v0.9 Background Intelligence** runs scheduled `Skill suggestions` and `Rule suggestions` (every 3 days, held as review drafts), plus weekly `Crystallization review` and `Insight detection`.
   - **Claude Code auto-memory** captures per-repo session learnings natively; **Cursor Rules** and **Codex `AGENTS.md`** provide native scoped instructions.
   - Re-summarizing personal history into draft rules or skills no longer justifies installing a second tool.
2. **Memory Management Is a Geek-Only Tax**
   - Even dedicated memory tools lose non-technical and busy users within days whenever the product assumes users want to curate memory, configure sync pipelines, or run CLI commands.
   - Adoption requires **zero-config cold start** (no mandatory memory database) and **in-flow, low-commitment interaction** ("try this one step once on the next task" rather than managing a rule library).
3. **The Only Defensible Bet Worth Proving First**
   - **An evidence-backed single-step behavioral upgrade against an independent bar, tried once in the next real task, and measured by actual rework saved vs. plain AI retro.**
   - Evidence gates, privacy/redaction boundaries, scope isolation, and transactional rollback are our **engineering foundation**. A real moat only exists once we prove — on blind, paired real tasks — that users rework measurably less and do not want to go back to their old workflow.

---

## 2. Capability Re-Tiering (`v0.7`)

| Track | Previous Role (`v0.6`) | `v0.7` Disposition | Rationale |
|---|---|---|---|
| **Single-Step Benchmark Retro + Try-Once Verification** | Part of multi-section `retro` | **Primary Focus (P0/P1)** | The core falsifiable hypothesis: beat plain AI retro on actual rework time, starting with zero Mem dependency. |
| **Zero-Mem-First Narrow Entry (Converged `retro` Core)** | Optional `--sessions` fallback | **Primary Focus (P0)** | `collider retro` defaults to zero-config, single-step output on user-supplied or current-project sessions; full multi-section / pack triage moves to explicit `--full`. |
| **In-Chat Read-Only MCP ("Try Once" Card)** | Not prioritized | **Gated Next Step (P1)** | Only after P0 proves rework reduction; brings value into existing chat hosts without building a heavy desktop app. |
| **Graph-First Nowledge Mem Adapter (`communities`, `crystals`, `bridges`, `evolves`)** | Mandatory strategic premise | **Downgraded to Optional Enrichment** | Keep the read-only adapter intact; never require Nowledge Mem for first run. Measure graph uplift separately rather than assuming it. |
| **`collider synthesize` (Cross-Project Distillation)** | Primary P0 track | **Downgraded to Optional Advanced** | Repetition across projects does not prove effectiveness or portability. Prove value in one project first; keep cross-project promotion gated on independent evidence and privacy checks. |
| **Upstream Three-Way Skill Evolution** | Primary P2 track | **Optional Advanced Only** | Only applies to already-verified practices with genuine upstream tracking needs; never part of first-run onboarding. |
| **Subgraph OKF Export / Diff** | Primary P1 track | **Frozen (Compat & Security Fixes Only)** | Format round-trip proves serialization works, not that users exchange subgraphs. Freeze new features until real user pull appears. |
| **Full-Catalog `audit` Rotation & `unobserved` Pruning** | Ongoing loop | **Frozen (Keep Targeted Diagnostics Only)** | Scanning hundreds of rules across sessions inflates noise. `v0.7` measures only the step being trialed; separate `unassessed` / `not_applicable` / `assessed_unobserved` and never auto-prune on absence alone. |
| **Flat `trial harvest` / Heavy Desktop App / Background Cron Suggestions** | Parked / Proposed | **Dropped from Default Path** | Directly collides with Nowledge Mem & native host auto-memory, or builds UI before proving rework reduction. |

---

## 3. Architectural Division of Labor

| System | Owns | Must NOT Be Duplicated By Memory Collider |
|---|---|---|
| **Nowledge Mem** *(optional enrichment)* | Conversation capture, entity/relation graph, community clustering, crystals, native background skill/rule drafts | Do not build a competing memory store, do not require Mem for cold start, and do not re-implement flat preference/rule harvesting. |
| **Coding Harnesses & Native Rules** *(Claude Code, Cursor, Codex, OpenCode, OMP, Alma)* | Live session execution, native auto-memory, repo-scoped rules, connector UI | Do not compete on generic session memory; only persist cross-host rules after a step is verified and the user explicitly asks to keep it. |
| **Memory Collider** | Evidence-gated single-step workflow upgrade (`evidence → suggestion`), zero-Mem-first `retro` core, privacy/L1-L2 redaction & budget gates, "try once" verification, and transactional multi-target compile/rollback when a verified step graduates | Raw memory storage, background cron rule-spam, unverified bulk pack installation, or heavy standalone UI before PMF is proven. |

---

## 4. Zero-Mem-First & In-Flow Interaction Design

### Single Converged Core (`internal/retro`)
- **No parallel pipeline:** `collider retro` and the future read-only MCP tool share the exact same `evidence → suggestion` engine inside `internal/retro`.
- **Default Narrow Mode (Zero-Config First Run):** Accepts explicit user-provided materials (`--input <file>`, `--stdin`) or an explicit current-project session via `internal/trace` — **no mandatory Nowledge Mem, no pre-synced external packs, no recursive disk scan**.
- **Explicit Full Mode (`--full`):** Retains v0.6's multi-section workflow retro, 4-bucket pack triage (`already_internalized` / `high_value_gap_pilot` / `heavy_needs_adaptation` / `not_applicable`), and optional Mem graph enrichment.
- **Evidence Integrity:** Capture middle-of-thread rework steps (not just first user + last assistant excerpts), verify citations against verbatim source spans, and never count a thread and its derived Crystal as two independent pieces of evidence.
- **Honest Silence:** Emit **at most one actionable card** (`what step to change / why with evidence / how to tell if it helped`), and explicitly distinguish `insufficient_evidence`, `blocked_by_privacy`, and `no_worthwhile_change`.
- **Unified Privacy & Egress Law:** Exported files, pasted inputs, Mem payloads, and MCP responses returned to remote hosts all pass the same fail-closed privacy gate, L1/L2 redaction, and budget controls. Zero persistent writes by default.

### Progressive Interaction Path
1. **Manual Cards (P0):** Validate rework reduction first using the converged core on blind paired tasks — zero UI investment before proof.
2. **Single-Host Read-Only MCP + "Try Once" (P1):** Expose one read-only suggestion tool over `internal/cli/mcp.go` for a host with UI-installable connectors and explicit authorization. "Try once" (`只试这次`) applies only to the current task and expires on completion with zero persistent writes.
3. **Optional Persistence & Task-Boundary Hook (P2):** Only after verified benefit may the user opt in to "keep in this project" (reusing existing transactional `apply` / `rollback`) or enable a lightweight, non-blocking task-boundary reminder hook.

---

## 5. Retained Engineering Invariants (Non-Negotiable)

All `v0.5` and `v0.6` safety and lifecycle guarantees remain strictly enforced:

1. **Progressive Funnel for External Packs:** External packs remain `role: benchmark` (read-only, statically scanned via `internal/upstream/scan.go`, never bulk-compiled into local targets).
2. **Manual-Invocation & Portability Respect:** Preserve `disable-model-invocation: true` semantics (never invert to always-on rules or penalize as `unobserved`) and respect pack dependency graphs and host-coupling checks.
3. **Structural Escalation Ladder:** When a rule fails repeatedly despite prose reminders, recommend escalating structurally (**Architecture → Types → Lint / Static Check → Regression Test → Prose Rule**) rather than adding more Markdown.
4. **Fail-Closed Privacy, Redaction & Rollback:** `privacy_spaces`, `known_projects`, L1/L2 redaction before any remote call, structured `patch_ops` with verbatim citation verification, and unified `history/<stamp>/manifest.json` transactional rollback.

---

## 6. North Star Success Metrics (`v0.7`)

Unit-test counts, schema checks, graph API call counts, and OKF round-trips are **not** proof of product value. Historical baselines (`v0.5`: `0 / 13` accepted proposals; old `audit`: `94.5% unobserved`) remain our honest floor.

`v0.7` is judged strictly on **measurable rework reduction and frictionless adoption**:

1. **Net Rework Reduction vs. Plain AI Retro (Primary North Star):** On blind, paired real recurring tasks (same model, same authorized inputs, same rubric, counting reading/verification/adoption overhead), Collider's single-step evidence-gated card must measurably reduce rework time compared to plain AI retro without degrading output quality.
2. **Observable Behavior Change:** Users actually execute the suggested step in the next real task (verified in logs/revisions), not merely clicking "looks good" on a report.
3. **Zero-Mem Cold-Start Friction:** A non-Mem user reaches a verifiable single-step card (or a clear explanation of why none was emitted) in under 3 minutes with zero unauthorized reads, egress, or persistent writes.
4. **In-Flow Zero-Terminal Adoption (P1 Gate):** Target users connect and complete their first "try once" trial inside their existing host UI without touching a terminal or hand-editing JSON.
