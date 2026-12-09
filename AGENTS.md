# AGENTS.md — Execution Guardrails for Memory Collider

> **Every coding agent (Claude Code, Codex, OpenCode, OMP, Cursor, Alma, etc.) MUST read this file before proposing plans, opening PRs, or writing code.**
>
> Memory Collider shipped a solid safety and lifecycle foundation through `v0.5.52`, then drifted into peripheral control-plane polishing while leaving its core mission mostly unbuilt. This file exists so no future execution agent repeats that drift.

---

## 1. Mission & North Star (Read This First)

Memory Collider is **NOT** a generic error-log bandaid bot, **NOT** another static skill installer, and **NOT** a competing memory database.

Memory Collider sits **above** personal knowledge-graph memory tools (primarily **Nowledge Mem**) and **between** external high-bar engineering methodologies and local coding harnesses to do two things personal memory alone cannot do:

1. **Break the Local Optimum Trap (External Cognitive Collision)**:
   Compare how the user *actually* works across real sessions and graph communities — **including smooth, zero-error but suboptimal routines** — against curated external methodology benchmarks and peer OKF packs, surfacing evidence-backed workflow upgrades and structural blind spots.
2. **Compound Graph Memory Across Projects (Graph-First Synthesis & Subgraph Exchange)**:
   Consume high-order graph structures (`communities`, `crystals`, `bridge nodes`, `evolution chains`) to distill isomorphic engineering principles repeated across ≥2 independent projects into portable, project-clean skills and exportable **Subgraph OKF → Harness Adapter** bundles.

- Full specification: [`docs/NORTH_STAR.md`](docs/NORTH_STAR.md)
- Evidence-backed diagnosis of why v0.5 drifted: [`docs/archive/v0.5-drift-audit.md`](docs/archive/v0.5-drift-audit.md)
- Active work queue: [`docs/ROADMAP.md`](docs/ROADMAP.md)

---

## 2. Mandatory Reading Order

Before starting non-trivial work, read in this exact order:

1. `AGENTS.md` (this file — hard guardrails & stop rules)
2. [`docs/NORTH_STAR.md`](docs/NORTH_STAR.md) (three-layer value model, dual outputs, success metrics)
3. [`docs/archive/v0.5-drift-audit.md`](docs/archive/v0.5-drift-audit.md) (the 7 verified v0.5 drift failures and anti-patterns)
4. [`docs/ROADMAP.md`](docs/ROADMAP.md) (active v0.6 P0/P1/P2 milestones and acceptance criteria)
5. [`CONTRIBUTING.md`](CONTRIBUTING.md) (engineering invariants and test gates)

---

## 3. Architectural Division of Labor (Do Not Duplicate Upstream/Downstream Tools)

| Layer | Owner | Owns | Does **NOT** Own |
|---|---|---|---|
| **Memory & Knowledge Graph** | Nowledge Mem (or equivalent local memory store) | Thread ingestion, entity/relation graph, community clustering, crystals, native single-memory skill drafting | Cross-user external benchmark collision, multi-harness compilation, Subgraph OKF → Harness Adapter diff/packaging |
| **Memory Value Activation & Collision** | **Memory Collider** | Graph-level cross-project methodology synthesis, external-benchmark Workflow Retro / Cognitive Diff, Subgraph OKF export & community-vs-OKF diff, upstream-aware 3-way evolution, transactional multi-target compilation & rollback | Raw memory storage, re-implementing flat single-memory scraping (`trial harvest` style), real-time runtime tool blocking |
| **Execution Runtime** | Coding Harnesses (Claude Code, Cursor, Codex, OpenCode, OMP, Alma) | Session execution, runtime hooks, context loading | Cross-harness canonical lifecycle & external methodology collision |

**Rule of thumb:** If a proposed feature scrapes individual raw memories one-by-one and summarizes them into generic rules, stop — that competes with Nowledge Mem at lower fidelity. Consume Mem's graph/community/crystal abstractions instead.

---

## 4. Pre-Work Alignment Gate (Answer Before Coding)

Before creating a branch or editing code, verify all four questions:

1. **Milestone Link**: Which `⏳ open` block in [`docs/ROADMAP.md`](docs/ROADMAP.md) does this task directly advance?
   - If none: **STOP and ask the maintainer** instead of inventing a side quest.
2. **Value Layer Check**: Does this move **Layer 2** (cross-project graph synthesis / Subgraph OKF) or **Layer 3** (external-benchmark cognitive collision / Workflow Retro)?
   - Peripheral Layer 1 control-plane polish (`doctor`, `team`, `schedule`, `appui`, `--help`, speculative edge cases, unit-test coverage padding) is **FROZEN** unless it blocks an active v0.6 milestone or fixes a reproducible P0 crash/privacy/data-loss bug.
3. **Anti-Duplication Check**: Does this leverage graph structures (`communities`, `crystals`, `bridges`, `evolves`) rather than flat single-memory scraping into a global `user-preferences` dump?
4. **Value Verification Check**: How will you verify **output quality** (real or high-fidelity multi-project / benchmark fixture), not just schema compliance or unit mocks?

---

## 5. Hard Stop Rules (Explicitly Forbidden)

- **⛔ Do NOT resume the v0.5.21–v0.5.52 micro-maintenance loop.**
  Do not open PRs to hunt untested CLI flags, tweak `doctor` wording, bump `appui` coverage, or cut micro-releases for peripheral plumbing.
- **⛔ Do NOT bulk-compile subscribed external packs into agent targets.**
  External methodology packs enter as **`benchmark` (read-only reference pool)** first, pass 4-bucket triage against the user's graph/habits, and advance only selected skills into **`pilot` → `active`**. Never dump a 60-skill pack straight into local targets.
- **⛔ Do NOT ignore manual-invocation semantics or pack dependency graphs.**
  Skills declaring `disable-model-invocation: true` (explicit slash commands or on-demand leaf principles) must never be misclassified as `trigger_mismatch` or auto-pruned as `unobserved`. When a rule keeps failing repeatedly, prefer escalating to a structural check (test, lint, type, script) instead of piling on more prose.
- **⛔ Do NOT expand flat `trial harvest` into global `user-preferences/SKILL.md`.**
  Project-specific details (app IDs, color hexes, repo-local APIs, single-project rules) must never leak into global cross-project skills.
- **⛔ Do NOT mistake safety tests for value tests.**
  `collider eval` (v0.5 golden suite) verifies the **safety floor** (anti-hallucination, anti-bloat). Passing it proves we did not emit garbage; it does **not** prove we produced cognitive lift.
- **⛔ Do NOT weaken existing v0.5 safety and privacy invariants.**
  Keep all of the following strictly intact:
  - Fail-closed privacy gates (`privacy_spaces`, `known_projects`, and `TestProductionNeverDiscardsAPrivacyDecision` — register any new privacy predicate there).
  - L1/L2 redaction before any remote LLM call.
  - Upstream static security scan (`internal/upstream/scan.go`) before any model reads external text.
  - Structured `patch_ops` only and verbatim evidence verification for machine-applicable patches.
  - Transactional atomic writes + unified `history/<stamp>/manifest.json` rollback.
  - `--json` stdout contract (one JSON document on stdout; diagnostics on stderr) and exit code `2` for blocked/refused states.
- **⛔ Do NOT leak personal/private data into this public repository.**
  Never commit real user paths, private project names, real personal sessions, real graph IDs, or secret-shaped tokens. Always verify with `scripts/check_public_hygiene.sh`.

---

## 6. Mechanical Repo Contracts & Verification Gate

Run these before reporting work done or opening a PR:

```bash
make check                      # gofmt, go vet, go test, phase0 unittest, -race, collider eval / --bloat
make cross                      # linux/amd64, linux/arm64, darwin/arm64, windows/amd64
./scripts/check_public_hygiene.sh
git diff --check
```

Keep these test-enforced contracts green:

- `TestRoadmapBlocksAreTickedWithAVersion` & `TestAnAbandonedBlockCarriesItsReason` (`internal/cli/roadmap_test.go`): every `## P<n>` heading in `docs/ROADMAP.md` MUST carry `✅ shipped x.y.z`, `⏳ open`, or `⛔ abandoned` (abandoned blocks require `**Conclusion.**` and ≥60 whitespace-separated tokens).
- `TestProductionNeverDiscardsAPrivacyDecision` (`internal/cli/privacy_lint_test.go`): never discard privacy predicate return values.
- `TestPromptsMatchThePhase0Copy` & `TestEmbeddedSetMatchesPhase0`: if Stage 1/2 prompts or golden eval fixtures change, keep `internal/collide/` and `phase0/` synchronized.
- `TestReadmeReferenceAnchorsExist` & command-surface doc tests (`internal/cli/release_test.go`): any new CLI command or flag must be documented in both `docs/reference.zh.md` and `docs/reference.en.md`.
- `TestSpecVersionsMatchTheCodeAndAreFresh`: refresh `docs/spec-versions.json` when external spec verification expires.
- Note on macOS `TMPDIR`: if `TMPDIR` sits under `/Users`, clear it when running `go test` so `TestProjectFilterDoesNotTreatATitleAsADirectory` is not tripped.
