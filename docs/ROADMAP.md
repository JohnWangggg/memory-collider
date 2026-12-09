# Roadmap and Work Backlog (`v0.6` North Star Reset)

> **STOP AND READ FIRST:** [`AGENTS.md`](../AGENTS.md) · [`docs/NORTH_STAR.md`](NORTH_STAR.md) · [`v0.5 Drift Audit`](archive/v0.5-drift-audit.md)
>
> **Previous Operating Log (`v0.5.21–v0.5.52`, archived):** [`docs/archive/ROADMAP-v0.5.md`](archive/ROADMAP-v0.5.md)

---

## Where the Project Stands (`v0.5.52` → `v0.6` Pivot)

- **Baseline:** `v0.5.52` shipped a rock-solid Layer 1 foundation — fail-closed privacy gates, L1/L2 redaction, 6-source trace ingestion, upstream static security scanning, verbatim-citation gatekeeping, transactional multi-target compilation, rollback, and 1,000+ passing tests.
- **Why we pivoted:** As documented in [`docs/archive/v0.5-drift-audit.md`](archive/v0.5-drift-audit.md), `v0.5.21–v0.5.52` drifted into a 32-release peripheral control-plane polishing loop while leaving the project's actual North Star (**Layer 2: cross-project graph synthesis & Subgraph OKF exchange** and **Layer 3: external-benchmark cognitive collision breaking the local optimum trap**) largely unbuilt.
- **Active Operating Contract (`v0.6`):**
  1. Work strictly from the `⏳ open` milestones below in priority order (`P0` → `P1` → `P2`).
  2. Every milestone requires **both** deterministic unit/contract tests **and** output-quality verification on realistic multi-project / benchmark fixtures (never mock-only rubber stamping).
  3. Preserve all `v0.5` safety, privacy, redaction, rollback, `--json`, and public-hygiene invariants.
  4. Never tick a block without a measured acceptance check and the shipping version (`✅ shipped x.y.z`).

## Frozen / Parked Tracks (Do Not Resume Without Explicit Maintainer Re-Approval)

- **v0.5.x peripheral micro-maintenance loop:** Hunting untested CLI edge cases, cosmetic `doctor` wording tweaks, `appui`/`team`/`schedule` polish, or coverage-padding PRs. Re-open **only** if a reproducible P0 crash, privacy regression, or data-loss bug blocks a `v0.6` milestone.
- **Expanding flat `trial harvest` into global `user-preferences/SKILL.md`:** Dumping truncated single memories into one global skill duplicates Nowledge Mem at lower fidelity and pollutes global trigger surfaces with project-private details. Replaced by graph-first synthesis below.

---

## P0 — Graph-First Nowledge Mem Context Adapter (`communities`, `crystals`, `bridges`, `evolves`)  ✅ shipped 0.6.0

**Problem.** `internal/mem/` currently ignores Nowledge Mem's highest-value graph abstractions (`list_communities`, `find_bridge_nodes`, `explore_graph`, `memory_evolves_chain`, `query_by_labels`), and `internal/collide/collide.go` passes crystal summaries only to Stage 1 while omitting them from Stage 2. Without a typed, privacy-aware graph adapter, neither cross-project synthesis nor benchmark-driven retro can leverage graph structure.

**Scope.**
- Extend `internal/mem/` with read-only, space-scoped MCP client methods for:
  - `list_communities` (community name, summary, member count, key members)
  - `list_crystals` (full crystal body, confidence/trust, provenance pointers — not title-only)
  - `find_bridge_nodes` (cross-community connectors)
  - `query_by_labels` / `explore_graph` / `memory_evolves_chain` (bounded depth/limit, read-only)
- Build a structured `GraphSnapshot` model with graceful degradation when a local Mem server is older or lacks specific tools (explicit warning, never silent zero-data success).
- Wire space-scoped privacy filtering and L1/L2 redaction for all graph payloads before any remote LLM call; register any new privacy predicate in `TestProductionNeverDiscardsAPrivacyDecision`.
- Surface relevant `crystals` and community summaries into Stage 2 collision context alongside `mem_skills`.

**Non-Goals.** Do not build a local graph database inside Memory Collider or mirror raw HawDB tables.

**Acceptance.**
- Unit + contract tests cover every new MCP graph call, malformed payloads, older-server graceful degradation, and space isolation.
- Privacy tests verify confirmed-local/withheld spaces never leak community/crystal text to remote gateways (`TestProductionNeverDiscardsAPrivacyDecision` green).
- Live/fixture verification against a multi-community graph confirms `GraphSnapshot` captures communities, crystals, and bridges with exact provenance IDs.
- `make check`, `make cross`, and `scripts/check_public_hygiene.sh` pass.

---

## P0 — Cross-Project Methodology Synthesis (`collider synthesize`)  ✅ shipped 0.6.0

**Problem.** Valuable engineering principles discovered repeatedly across independent projects remain trapped inside single-project memories, while `trial harvest` flattens individual memories into a polluted global `user-preferences/SKILL.md` full of repo-specific details.

**Scope.**
- Introduce a graph-first synthesis command (`collider synthesize`) that consumes `GraphSnapshot` (`communities` + `crystals` + `bridge nodes` + provenance) to detect **isomorphic engineering principles repeated across ≥2 independent projects/communities**.
- Enforce a hard **Portability & Scope Separation Gate**:
  - Require **≥2 distinct project/community provenance citations** for any global cross-project skill candidate.
  - Reject or route single-project rules (repo-local paths, app/bundle IDs, color hexes, product-specific APIs) to project scope instead of global canonical skills.
  - Strip project-private nouns while preserving concrete, verifiable methodology structure (trigger conditions, hard checks, failure modes, provenance references).
- Support human review (`--json`, Markdown report, interactive review/adopt) feeding into existing transactional canonical storage and multi-target compilation/rollback.
- Document `collider synthesize` and all flags in both `docs/reference.zh.md` and `docs/reference.en.md`.

**Non-Goals.** Do not auto-apply synthesized skills without human review; do not replace Nowledge Mem's own single-memory crystal creation.

**Acceptance.**
- Multi-project fixture test (≥3 synthetic projects sharing 2 cross-project principles plus project-specific noise) extracts the 2 portable principles with ≥2 provenance links each and rejects 100% of single-project leaks from global output.
- Dry-run / `--json` contract, L1/L2 redaction, privacy fail-closed, and transactional adopt + rollback tests pass.
- Real dogfooding verification confirms synthesized candidates are clean, genuinely cross-project, and free of single-project trivia.
- `make check`, `make cross`, and `scripts/check_public_hygiene.sh` pass.

---

## P0 — Benchmark-Driven Cognitive Collision & Workflow Retro (`collider retro`)  ✅ shipped 0.6.0

**Problem.** Current Stage 1 discards every smooth, error-free session, and Stage 2 can only emit micro-patches. As a result, Memory Collider cannot detect the *Local Optimum Trap* (recurring routines that succeed without errors yet lag behind high-bar external engineering methodologies), producing `0` upstream methodology upgrades in real usage.

**Scope.**
- Implement **Mode B output** (Cognitive Diff / Workflow Retro) via `collider retro` alongside existing reactive `collider collide`:
  - Inputs: user's domain habits (`GraphSnapshot` communities/crystals + representative recent session patterns — **explicitly including smooth, zero-error recurring workflows**), current canonical skills/rules, recurring audit violations, and curated external methodology benchmarks (upstream playbooks or peer OKF packs).
  - Support **Upstream Pack Onboarding Triage** (`collider retro --upstream <name>`) to classify newly subscribed external packs into four progressive-adoption buckets (*Already Internalized*, *High-Value Gap / Pilot*, *Heavy / Needs Adaptation*, *Not Applicable*) before anything is compiled to targets.
  - Outputs: a human-first, evidence-backed Markdown + `--json` Cognitive Diff report organized into five actionable sections:
    1. **Structural Workflow Gaps** (local habit pattern vs named external benchmark clause, with concrete behavioral contrast)
    2. **Mature Cross-Project Principles & Steering Vocabulary** (candidates ready for `synthesize` / promotion, plus concise named principles useful for human steering)
    3. **Structural Escalation Candidates** (recurring violations that should graduate from Markdown prose to tests, lints, types, or verification scripts)
    4. **Stale / Mis-scoped Rules** (global rules polluted by single-project details or long-term `unobserved` auto-triggered rules to demote/prune)
    5. **Optional Follow-Up Actions** (explicit pilot/promotion/adoption hooks, never forced bulk installs or unsupervised auto-rewrites)
- Enforce a strict **Anti-Fluff Verification Gate** tailored to Mode B:
  - Every finding must cite **≥2 local evidence pointers** (communities, crystals, or threads) and a **verbatim/anchored external benchmark reference**.
  - Generic textbook advice without concrete local behavioral contrast is dropped; zero genuine gaps produces an explicit quiet report.
- Run all external benchmark text through `internal/upstream/scan.go` before any LLM sees it, and enforce existing privacy/redaction/budget controls.
- Document `collider retro` and its flags in `docs/reference.zh.md` and `docs/reference.en.md`.

**Non-Goals.** Do not weaken Stage 1/2 reactive `collider collide` guardrails or convert `retro` into unsupervised auto-rewriting.

**Acceptance.**
- Fixture test with smooth, zero-error sessions exhibiting a known suboptimal pattern (e.g., code-first without reproducible test/spec verification) collided against an external methodology benchmark surfaces the exact gap with ≥2 local citations + benchmark anchor.
- Negative control fixture (workflow already follows the benchmark) produces an empty/quiet retro report (anti-fluff circuit breaker verified).
- Security scan, privacy fail-closed, L1/L2 redaction, budget pre-check, and `--json` contract tests pass.
- `make check`, `make cross`, and `scripts/check_public_hygiene.sh` pass.

---

## P1 — Benchmark-Only Subscriptions, Pilot Lifecycle & Manual-Invocation-Aware Auditing  ✅ shipped 0.6.0

**Problem.** Real dogfooding showed `94.5%` (`1,309 / 1,385`) `unobserved` audit verdicts because unbound upstream skills were rotated against unrelated engineering sessions. Furthermore, stress-testing against large real-world packs (e.g., 60-skill multi-tier suites like `pstack`) revealed two structural gaps: (1) subscriptions lack an explicit `benchmark`-only role vs `pilot`/`active` lifecycle, risking bulk target pollution; (2) skills declaring `disable-model-invocation: true` (explicit slash commands and on-demand leaf principles) can be misjudged as `trigger_mismatch` or auto-pruned as `unobserved`.

**Scope.**
- Introduce explicit upstream/skill adoption lifecycle roles:
  - `benchmark`: synced, scanned, and available to `collider retro` / triage, but **never compiled to targets** and **excluded from passive `collider audit` rotation**.
  - `pilot`: small-batch adopted skills (typically 3–5) tracked with observation window metrics before promoting to `active` or retiring via rollback.
  - `active` / `ignored`: promoted canonical skills vs explicitly skipped upstream entries.
- Add curated, opt-in engineering methodology benchmark presets/guidance for `collider init` (keeping zero network access during tests).
- Parse and respect `disable-model-invocation: true` across `internal/skill/catalog.go`, `internal/collide/`, and `internal/audit/`:
  - Never emit spurious `trigger_mismatch` proposals for intentionally manual skills.
  - Exclude manual-only skills from passive `unobserved` bloat-prune penalties; track explicit invocation signals separately.
- **Stop always-on prose/rule targets from silently inverting a manual skill into an always-on rule.**
  Measured on a real 58-skill pack ([experiment](experiments/2026-12-09-pstack-benchmark-ingest.md)):
  a skill-dir target preserves `disable-model-invocation: true`, while `agents_md` strips the
  frontmatter and inlines the body into the always-resident preamble, and `cursor` strips the flag
  while hardcoding `globs: ["**/*"]`. 57 of that pack's 58 skills declare the flag; bulk-inlining
  them into `AGENTS.md` costs ~37.8k resident tokens in `mode: full` (41.9k with frontmatter), or
  ~14.1k tokens with 26/58 skills truncated under the default 300-token `guardrails_summary` cap.
  An always-on target (`agents_md`, `cursor`) must either **refuse** a manual-invocation skill with
  a named reason, or emit a bounded index that points at the skill directory instead of copying the body.
- Mark flat `trial harvest` global dumping into `user-preferences` as legacy/discouraged in CLI help and manuals, guiding users toward `collider synthesize` and scope-clean skills.

**Acceptance.**
- Config and audit rotation tests prove `benchmark`-role upstreams never plan target writes and never inflate passive `unobserved` verdicts; `unobserved` ratio drops sharply on realistic multi-upstream fixtures.
- Fixtures containing `disable-model-invocation: true` skills verify zero false `trigger_mismatch` or passive `rule_bloat_prune` verdicts.
- A manual-invocation skill compiled to an always-on target (`agents_md`, `cursor`) either refuses with a named reason or produces a bounded index; a test fails if its body is silently inlined as always-on.
- The quarantine path is exercised against a real pack: blocking findings still exit 2 and write nothing.
- Existing `audit` ledger compatibility (`audit_verdicts.jsonl`, `audit_violations.jsonl`, `rule_bloat_prune`) remains intact.
- Updated docs (`docs/reference.zh.md`, `docs/reference.en.md`) pass command-surface and anchor tests.
- `make check`, `make cross`, and `scripts/check_public_hygiene.sh` pass.

---

## P1 — Skill Pack Dependency Graph & Harness Portability Analysis  ✅ shipped 0.6.0

**Problem.** Real multi-tier engineering skill packs are not flat collections of independent Markdown files: hub orchestrators reference sibling skills (`../<name>/SKILL.md`), repo-level `agents/` definitions, helper `scripts/`, and harness-specific plugins or directories (e.g., `.cursor/skills/`, host-specific model rules). `internal/skill/catalog.go` currently treats each `SKILL.md` as isolated, so partial adoption silently creates broken links or cross-harness runtime failures.

**Scope.**
- Add a lightweight static analyzer during `sync`, `retro` triage, and `adopt` that extracts:
  - **Intra-pack skill references** (relative `../<skill>/SKILL.md` paths, named bundled skills, sibling `agents/` / `playbooks/` / `references/` dependencies).
  - **External plugin & harness coupling markers** (hardcoded single-harness paths such as `.cursor/skills/`, host-only plugins, or target-specific rule files).
- Classify skills into **Standalone Leaf** (safe for isolated `pilot` adoption) vs **Composite / Hub** (requires bundled dependencies or manual adaptation) and surface dependency/portability findings in CLI output and `--json`.
- When adopting a coupled skill across targets, warn before creating broken links and support preserve-zone local portability adaptations that survive upstream three-way merges.

**Acceptance.**
- Fixture test modeling a multi-tier pack (hub orchestrator + sibling leaf principles + host-specific plugin/path refs) accurately builds the dependency graph, distinguishes standalone leaves from composite hubs, and flags every host-coupling marker.
- Adopting a hub without its dependencies emits an explicit actionable warning (and structured `--json` field) rather than silently shipping broken references.
- `make check`, `make cross`, and `scripts/check_public_hygiene.sh` pass.

---

## P1 — Subgraph OKF Export, Harness Adapter Packaging & Community Diff (`collider subgraph`)  ✅ shipped 0.6.0

**Problem.** `internal/upstream/okf.go` only parses external OKF files one-way. The original peer-exchange vision — slicing a vertical domain subgraph out of a local knowledge graph into an anonymized **Subgraph OKF → Harness Adapter** bundle, and diffing peer OKF bundles against a local community — does not exist yet.

**Scope.**
- Add `collider subgraph export`:
  - Select a slice by `--community`, `--label`, `--entity`, or `--space` from `GraphSnapshot`.
  - Run mandatory L1/L2 redaction + PII/project-path scrubbing + public-hygiene checks before writing output (fail-closed if unredacted secrets or private path shapes remain).
  - Emit a self-contained OKF bundle (`index.md` / manifest, `crystals/`, `procedures/`, `skills/`, provenance & trust metadata) and optionally compile a multi-harness adapter directory (`.claude/skills`, `.cursor/rules`, `AGENTS.md` snippet).
- Add `collider subgraph diff`:
  - Scan an external/peer OKF bundle through `internal/upstream/scan.go`.
  - Compare it structurally against a matching local community / canonical skills, highlighting complementary procedures, conflicting rules, and upgrade candidates.
- Document commands and flags in `docs/reference.zh.md` and `docs/reference.en.md`.

**Acceptance.**
- Round-trip test: export a synthetic multi-note domain subgraph → verify zero private path/secret leakage → re-ingest via `internal/upstream/okf.go` without loss → compile into target harness adapters.
- `subgraph diff` fixture test distinguishes: (a) missing high-value peer procedure, (b) already-covered local practice, and (c) local environment conflict.
- `make check`, `make cross`, and `scripts/check_public_hygiene.sh` pass.

---

## P1 — Value-Quality Eval Suite (Cognitive Lift & Cross-Project Synthesis Benchmarks)  ✅ shipped 0.6.0

**Problem.** The `v0.5` golden eval (`collider eval` / `phase0/evals/golden_cases.json`) validates only the **safety floor** (anti-hallucination and anti-bloat on negative friction traces). Because value quality was never measured, autonomous runs optimized plumbing instead of insight quality.

**Scope.**
- Extend the evaluation harness (keeping existing 50-case safety eval + `--bloat` untouched and green) with a dedicated **value-quality benchmark suite** covering:
  1. **Cross-project synthesis purity:** must extract true multi-project principles and reject single-project leaks.
  2. **Zero-error workflow retro:** must detect concrete suboptimal habits against an external rubric with grounded multi-evidence citations.
  3. **Anti-fluff negative controls:** must stay silent when a workflow already satisfies the benchmark or lacks multi-session evidence.
  4. **Subgraph diff accuracy:** must separate genuine peer upgrades from local environment overrides.
- Support both deterministic mock/structural CI checks (no network/keys) and optional live-model scoring reports (untracked, matching existing `last_real_eval.json` hygiene rules).

**Acceptance.**
- New value-eval suite runs in mock mode under `make check` and fails measurably when synthesis purity checks, zero-error habit detection, or anti-fluff gates are disabled (reverse-verified).
- `TestPromptsMatchThePhase0Copy` and `TestEmbeddedSetMatchesPhase0` remain green.
- `make check`, `make cross`, and `scripts/check_public_hygiene.sh` pass.

---

## P2 — Graph-Aware Upstream Three-Way Skill Evolution  ✅ shipped 0.6.0

**Problem.** Even with tracked upstreams (`Base` vs `Upstream` vs `Local`), real-world upgrades (`upstream_upgrade`) stayed at `0` because evolution relied exclusively on short-window error traces rather than combining upstream methodology evolution with local overrides, graph crystals, and multi-week behavioral evidence.

**Scope.**
- Close the full Git-style cognitive merge loop: `(Base + Upstream diff) × (Local Override + Preserve Zones) × (Graph Crystals + Real Sessions)` so upstream methodology improvements trigger evidence-backed, preserve-zone-safe upgrade proposals — even when local sessions did not hit hard errors, provided local workflow evidence shows the upstream upgrade closes a real gap.
- Ensure upgrades can flow seamlessly from `collider retro` / `collider subgraph diff` into the existing human-gated `collider apply` transactional pipeline and `collider rollback`.

**Acceptance.**
- End-to-end fixture test demonstrates a tracked upstream adding a new engineering check, local skill holding custom preserve-zone constraints, and local graph/sessions lacking that check → produces a preserve-zone-intact `upstream_upgrade` patch that applies cleanly and rolls back cleanly.
- Negative fixture where local graph/sessions already practice the check produces zero spurious churn.
- `make check`, `make cross`, and `scripts/check_public_hygiene.sh` pass.

---

## How an Execution Turn Works in `v0.6`

1. Read [`AGENTS.md`](../AGENTS.md), [`docs/NORTH_STAR.md`](NORTH_STAR.md), and [`docs/archive/v0.5-drift-audit.md`](archive/v0.5-drift-audit.md) and pass the **4-question Pre-Work Alignment Gate**.
2. Check actual repo state (`git status`, `git log -5`, `git tag --sort=-v:refname | head -3`) — never assume state from prose.
3. Pick the highest-priority `⏳ open` block above (`P0` → `P1` → `P2`). Break large milestones into vertical, verifiable slices rather than sprawling rewrites.
4. Implement + write regression and output-quality tests; reverse-verify key gates by disabling the check and confirming the test fails.
5. Run the full verification gate (clear `TMPDIR` on macOS if it sits under `/Users`):
   ```bash
   make check
   make cross
   ./scripts/check_public_hygiene.sh
   git diff --check
   ```
6. Update `docs/reference.zh.md` and `docs/reference.en.md` for any CLI/flag additions, refresh `docs/spec-versions.json` when due, and tick a completed block here with `✅ shipped x.y.z` only after its acceptance criteria are measured and released.

## Definition of Done (`v0.6`)

All `P0` and `P1` blocks above are ticked with measured release versions (or explicitly `⛔ abandoned` with `**Conclusion.**` and empirical evidence), `make check` / `make cross` / `scripts/check_public_hygiene.sh` are green, and real-world dogfooding demonstrates non-zero cognitive lift against the North Star metrics in [`docs/NORTH_STAR.md`](NORTH_STAR.md).
