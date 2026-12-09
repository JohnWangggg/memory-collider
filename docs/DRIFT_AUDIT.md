# v0.5 Drift Audit & Problem Post-Mortem (2026-12-09)

> **Purpose:** Document the exact, evidence-backed reasons Memory Collider drifted off its original mission between `v0.1` and `v0.5.52`, so future maintainers and execution agents understand **why** `v0.6` resets priorities and never repeat the same failure modes.
>
> All real-world dogfooding metrics below are anonymized for public-repository hygiene.

---

## Executive Summary

Through `v0.5.52`, Memory Collider achieved strong engineering hygiene: fail-closed privacy gates, L1/L2 redaction, multi-source trace ingestion, upstream static security scanning, verbatim-citation gatekeeping, transactional multi-target compilation, rollback manifests, and 1,000+ passing tests.

Yet real-world dogfooding revealed a stark mismatch: **we over-engineered the vault and safety valves while leaving the core engine — mining graph memory value and colliding local habits against external methodologies — largely unbuilt or idling.**

---

## The 7 Verified Drift Failures

### 1. Mission Slippage: Cognitive Collision Engine → Skill Lifecycle Control Plane
- **Evidence in Repo:** `README.md` / `README.en.md` narrowed the positioning to *"a local-first lifecycle control plane for agent skills"*, and the previous `docs/ROADMAP.md` stated that *"what is left is mostly interoperability with the published Agent Skills specification and a handful of thin spots that no test covers yet."*
- **Consequence:** Without an explicit `AGENTS.md` or `docs/NORTH_STAR.md`, subsequent autonomous coding agents interpreted the repo's primary job as hardening CLI control-plane plumbing rather than delivering cognitive lift.

### 2. Engine Straitjacket: Blind to Smooth, Zero-Error Suboptimal Habits
- **Code Locations:**
  - `internal/collide/prompts/stage1_extractor.md` explicitly discards every session that ran smoothly without explicit errors, retries, or user interruptions.
  - `internal/collide/prompts/stage2_collider.md` constrains all outputs to micro-patches on an existing skill or single-line project rule appends.
- **Real Dogfooding Evidence:** Across **11 real `collide` runs** on an active multi-project workspace:
  - Total accepted proposals: **13** (`10` single-project `project-rules:new_rule`, `3` `trigger_mismatch` description edits).
  - Total applied patches: **8** — **100% (`8/8`) were single-project defensive rule appends**.
  - Accepted `upstream_upgrade` or `missing_guardrail` methodology upgrades: **0**.
- **Root Cause:** The *Local Optimum Trap* mostly manifests as **error-free mediocrity** — habits that succeed every time while remaining structurally inferior to high-bar external workflows. A pure negative-friction filter drops 100% of that signal before Stage 2 ever runs.

### 3. Knowledge Graph Underutilization (Goldmine Untapped)
- **Code Locations:**
  - `internal/mem/context.go` reads spaces, working memory, `find_skills`, and crystal summaries.
  - `internal/mem/constraints.go` uses `memory_search` strictly as a **defensive veto list** (preventing collisions from contradicting past decisions).
  - `internal/collide/collide.go` passes `briefing` (including `crystals`) only to Stage 1 as background context; Stage 2 (`collideSpace`) receives only `mem_skills` and **never sees `crystals` or graph communities**.
  - Repo-wide search for graph/community APIs (`list_communities`, `explore_graph`, `find_bridge_nodes`, `memory_evolves_chain`, `query_by_labels`) across `internal/`: **0 matches**.
- **Real Dogfooding Evidence:** Against a mature local Nowledge Mem graph (~1,300+ memories, ~4,400+ entities, 45 communities, 4 high-signal crystals, ~18k threads, 0 native skills), Memory Collider treated Nowledge Mem almost exclusively as a raw transcript dump plus a negative veto table.

### 4. Flat Memory Scraping (`trial harvest`) Polluted Global Skills & Duplicated Upstream Tools
- **Code Locations:** `internal/cli/trial_harvest.go`, `internal/trial/prompts/classify.md`, `internal/trial/prompts/distill.md`.
- **What Happened:** `trial harvest` iterates flatly over `/memories/by-type/{preference,procedure,learning}` via `mem_fs`, truncates each isolated memory, compresses it into a ≤140-character imperative line, and routes approved lines into a single global `user-preferences/SKILL.md`.
- **Two Failure Modes Created:**
  1. **Project-private leakage into global scope:** Repo-specific APIs, UI hex colors, single-app billing/release steps, and narrow project heuristics accumulated inside one catch-all global skill, diluting its trigger surface (this directly caused the abandoned description-rewrite incident archived in `docs/archive/ROADMAP-v0.5.md`).
  2. **Wrong architectural layer:** Scraping flat individual memories competes directly with Nowledge Mem's and coding harnesses' own native skill extraction — at lower fidelity, because it throws away entity graphs, community clusters, and cross-project provenance.

### 5. Subgraph OKF ↔ Harness Adapter Exchange Only Half-Built
- **Code Location:** `internal/upstream/okf.go`.
- **What Exists:** One-way passive ingestion — reading external OKF directories and converting procedural notes (`procedure`, `playbook`, `guardrail`, `rule`) into upstream `Skill` entries.
- **What Is Missing:**
  - Slicing a local domain subgraph (`community` / `label` / `entity` / `space`) out of Nowledge Mem into an anonymized, provenance-tagged **Subgraph OKF** bundle.
  - Compiling a Subgraph OKF bundle into portable multi-harness adapter artifacts.
  - Structured diffing between an external domain OKF bundle and the user's corresponding local graph community.

### 6. Misaligned Upstream Benchmarks & High-Noise Audit Rotation
- **Real Dogfooding Evidence:**
  - When configured with generic document/creative skill packs (e.g., slide/document/art templates) instead of engineering methodology benchmarks — while local `bindings.yaml` remained empty — `collider audit` rotated through irrelevant upstream skills.
  - Across **1,385 recorded `audit_verdicts`**, **1,309 (`94.5%`) were `unobserved`**.
- **Root Cause:** No curated engineering-methodology benchmark presets during onboarding, and audit rotation did not prioritize bound/active skills over unbound generic upstream templates.

### 7. Autonomous Engineering Spin (`v0.5.21–v0.5.52`) & Missing Value-Side Eval
- **Evidence in Repo:** `CHANGELOG.md` and `docs/archive/ROADMAP-v0.5.md` record **32 consecutive micro-releases (`v0.5.21–v0.5.52`)** fixing peripheral control-plane edge cases (`doctor`, `schedule`, `team`, `mcp` handshake, frontmatter bounds, `appui` counters, `--help` formatting). Zero releases in that span improved cognitive insight quality or graph synthesis.
- **Root Cause:** Two feedback loops reinforced the drift:
  1. The old roadmap loop contract incentivized picking any untested CLI assumption, fixing it, and cutting a release.
  2. `collider eval` only measured the **safety floor** (anti-hallucination, anti-bloat on synthetic friction threads), with zero evaluation cases measuring **cognitive lift**, **cross-project synthesis purity**, or **zero-error suboptimal habit detection**.

---

## Non-Negotiable Assets Kept from v0.1–v0.5

Correcting the drift does **not** mean rewriting the codebase or weakening discipline. The following `v0.5` subsystems are hard-won assets and remain mandatory invariants in `v0.6`:

1. **Privacy Fail-Closed Architecture:** `privacy_spaces`, `known_projects` first-run gate, space-bucketed remote payloads, and syntactic lint `TestProductionNeverDiscardsAPrivacyDecision`.
2. **L1/L2 Redaction & Public Hygiene:** Built-in secret/entropy masking, per-space redaction dictionaries, and `scripts/check_public_hygiene.sh`.
3. **Six-Source Deduplicated Trace Ingestion:** Nowledge Mem, Claude Code, OpenCode, Cursor, Devin CLI, and OMP with Session UUID dedup and watermarks.
4. **Upstream Static Security Scanner:** Blocking hidden Unicode, pipe-to-shell, secret exfiltration, and prompt injection before any model reads external text (`internal/upstream/scan.go`).
5. **Structured Patch Gatekeeper & Transactional Rollback:** Whitelisted `patch_ops`, verbatim citation checks, preserve-zone protection, atomic writes, and unified `history/<stamp>/manifest.json` rollback.
6. **Multi-Target Compiler & Cross-Platform Release Hygiene:** Canonical compilation to multiple agent harnesses, `--json` contracts, exit code `2` semantics, and `make check` / `make cross`.

---

## Audit-to-Roadmap Mapping

| Drift Failure | Resolving v0.6 Milestone in [`docs/ROADMAP.md`](ROADMAP.md) |
|---|---|
| #1 Mission slippage & #7 Engineering spin | `AGENTS.md` + `docs/NORTH_STAR.md` + frozen v0.5 maintenance loop + v0.6 Roadmap reset |
| #3 Graph underutilization | **P0** — Graph-First Nowledge Mem Context Adapter |
| #4 Flat `trial harvest` global pollution | **P0** — Cross-Project Methodology Synthesis (`collider synthesize`) + deprecate flat global dumping |
| #2 Blind to zero-error habits & patch-only straitjacket | **P0** — Benchmark-Driven Cognitive Collision & Workflow Retro (`collider retro`) |
| #6 Benchmark mismatch & 94.5% `unobserved` audit noise | **P1** — Benchmark-Only Subscriptions, Pilot Lifecycle & Manual-Invocation-Aware Auditing + **P1** — Skill Pack Dependency Graph & Harness Portability Analysis |
| #5 Half-built Subgraph OKF exchange | **P1** — Subgraph OKF Export, Harness Adapter Packaging & Community Diff |
| #7 Safety-only eval suite | **P1** — Value-Quality Eval Suite (Cognitive Lift & Synthesis Purity) |
| #2 + #3 + #5 End-to-end convergence | **P2** — Graph-Aware Upstream Three-Way Skill Evolution |
