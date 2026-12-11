# Memory Collider — North Star & Product Architecture (`v0.7`)

> **Status:** Active North Star Specification (`v0.7` Re-Aligned — External Methodology Collision)
>
> **Companion Docs:** [`AGENTS.md`](../AGENTS.md) · [`docs/ROADMAP.md`](ROADMAP.md) · [`v0.6 Roadmap (archived)`](archive/ROADMAP-v0.6.md) · [`v0.5 Drift Audit (archived)`](archive/v0.5-drift-audit.md)

---

## 1. Positioning & Core Thesis

**Memory Collider is NOT a second memory system, NOT a static skill store, and NOT an inward-only AI retro prompt.**

It exists to solve the **Personal Memory Local-Optimum Trap**: tools that only mine your own past (**Nowledge Mem** self-retro drafts, **`deja-vu`** local session search, **Claude Code** auto-memory, or pasting a PR into a plain AI prompt) inevitably reinforce your existing habits. Breaking out of your own blind spots requires **colliding external top-tier methodologies against your actual work traces and local rules**.

### Why Outward × Inward Collision Is the Real Moat

1. **Inward-Only Retro Is Commoditized (Empirically Confirmed `2026-12-11`)**
   - Upstream tools (**Nowledge Mem v0.9 Background Intelligence**, **`deja-vu` / `magpie-deja`**, native **Claude Code / Cursor / Codex** memory) already cover local log search and inward self-summarization.
   - Our own blind counterfactual screening (`2026-12-11`) confirmed that stripping away external benchmark packs reduces `retro` to an inward-only prompt that merely ties/loses (`3 wins · 4 losses · 3 ties`) against a 15-line plain AI prompt on frontier models.
2. **External Benchmark Pack Triage + Three-Way Collision Is Still Wide Open**
   - Heavy AI coding users hoard external `SKILL.md` packs (`obra/superpowers`, `anthropics/skills`, `trailofbits/skills`, `samber/cc-skills-golang`, `twostraws/SwiftUI-Agent-Skill`, etc.) without knowing which skills they already practice, which would clash with their local toolchain, or which 2–3 genuinely fill a proven gap.
   - Running **security-scanned external packs** against **real cross-tool traces + Nowledge Mem graph context** delivers four things no inward-only tool provides together:
     1. **4-Bucket Progressive Pack Triage** (`already_internalized` / `high_value_gap_pilot` / `heavy_needs_adaptation` / `not_applicable`) grounded in verbatim local evidence;
     2. **Cognitive Diff & Structural Escalation** showing exact blind spots between local habits and external expert workflows;
     3. **Upstream-Aware Three-Way Evolution** (`Upstream` × `Local Override` × `Real Threads`) so upstream methodology improvements merge cleanly without clobbering local constraints;
     4. **Subgraph OKF Harness Adapters** — slicing a verified domain subgraph into an anonymized, shareable bundle and diffing peer bundles against local workflows.

---

## 2. Capability Tiering (`v0.7` Re-Aligned)

| Track | `v0.7` Role | Rationale |
|---|---|---|
| **External Pack Subscription, Security Scan & 4-Bucket Triage (`sync` + `retro --upstream`)** | **Primary Focus (P0)** | Flagship differentiation: stop blindly installing external skills; triage real-world packs against real behavior with verbatim evidence. |
| **Upstream-Aware Three-Way Collision & Evolution (`collide` + `retro --emit-report` + `apply`/`rollback`)** | **Primary Focus (P1)** | Closes the Git-style cognitive evolution loop (`Upstream` + `Local Override` + `Real Threads`) with transactional cross-host compile and rollback. |
| **Subgraph OKF Export & Peer Diff (`collider subgraph`)** | **Core Ecosystem Track (P2)** | Turns domain-level distilled practices into portable, anonymized Harness Adapters that communities can exchange and collide locally. |
| **Nowledge Mem Graph Enrichment & Multi-Source Local Traces** | **First-Class Optional Adapters** | Nowledge Mem (`communities`, `crystals`, `bridges`, `evolves`) gives the richest cross-session signal; local coding-agent logs keep non-Mem cold start working cleanly. |
| **Zero-Mem Narrow `--input` / `--stdin` Single-Step Retro** | **Retained Utility Mode (Non-Core)** | Useful zero-config preview/CLI helper with `stepParrotsRubric` safety gate, but explicitly **not** the primary product thesis (`⛔ abandoned` as standalone moat). |
| **Full-Catalog `audit` Rotation, Flat `trial harvest`, Heavy Standalone UI, Background Cron Spam** | **Frozen / Dropped** | High noise or premature surface area; keep targeted diagnostics and explicit user-triggered runs. |

---

## 3. Architectural Division of Labor

| System | Owns | Must NOT Be Duplicated By Memory Collider |
|---|---|---|
| **Nowledge Mem** *(first-class optional enrichment)* | Cross-app conversation capture, entity/relation graph, community clustering, crystals, working memory, inward self-retro drafts | Do not build a competing memory store, and do not re-implement flat inward preference harvesting. |
| **Local Session Indexes (e.g. `deja-vu`, harness logs)** | Fast local transcript search, line blame, pre-commit restore, agent handoff | Do not compete on raw transcript indexing; consume local traces as read-only evidence inputs. |
| **Coding Harnesses & Native Rules** *(Claude Code, Cursor, Codex, OpenCode, OMP, Alma)* | Live session execution, native auto-memory, repo-scoped rules | Do not dump unverified external packs into native rule folders; compile only reviewed, explicitly adopted changes with rollback. |
| **Memory Collider** | External pack fetching & static security scanning, **4-bucket progressive pack triage**, **Upstream × Local × Traces three-way collision & evolution**, **Subgraph OKF** bundles, fail-closed privacy/L1-L2 redaction, and transactional multi-target `apply` / `rollback` | Raw memory storage, inward-only generic retro without external benchmarks, background cron rule-spam, or bulk pack installs. |

---

## 4. Retained Engineering Invariants (Non-Negotiable)

All `v0.5`, `v0.6`, and `v0.7` safety and lifecycle guarantees remain strictly enforced:

1. **Progressive Funnel for External Packs:** External packs remain `role: benchmark` (read-only, statically scanned via `internal/upstream/scan.go`, never bulk-compiled into local targets).
2. **Manual-Invocation & Portability Respect:** Preserve `disable-model-invocation: true` semantics (never invert to always-on rules or penalize as `unobserved`) and respect pack dependency graphs and host-coupling checks.
3. **Structural Escalation Ladder:** When a rule fails repeatedly despite prose reminders, recommend escalating structurally (**Architecture → Types → Lint / Static Check → Regression Test → Prose Rule**) rather than adding more Markdown.
4. **Fail-Closed Privacy, Redaction & Rollback:** `privacy_spaces`, `known_projects`, L1/L2 redaction before any remote call, structured `patch_ops` with verbatim citation verification, anti-rubric-parrot gating, and unified `history/<stamp>/manifest.json` transactional rollback.

---

## 5. North Star Success Metrics (`v0.7` Re-Aligned)

Unit-test counts and synthetic mocks are **not** proof of product value. Memory Collider is judged on whether **external methodology collision** concretely upgrades real workflows without causing rule bloat:

1. **Real-World Pack Compatibility:** Real community skill packs (`superpowers`, `trailofbits/skills`, `anthropics/skills`, `samber/cc-skills-golang`, `mattpocock/skills`, `SwiftUI-Agent-Skill`) sync, security-scan, and triage cleanly without silently dropping valid skills on harmless frontmatter variations.
2. **Triage Precision & Context Savings:** 4-bucket triage accurately filters out `already_internalized` and `not_applicable` skills (preventing context bloat) while surfacing concrete, evidence-backed `high_value_gap_pilot` gaps that the user would not have spotted from inward-only self-retro.
3. **Verified Adoption & Zero-Regret Evolution:** Adopted pilot skills and three-way upstream merges demonstrably improve real recurring workflows and roll back cleanly via `history/<stamp>/manifest.json` when an adoption does not pay off.
4. **Zero Privacy/Security Regressions:** 0 unauthorized project egress, 0 unredacted secret leaks, 0 un-scanned external pack reads.
