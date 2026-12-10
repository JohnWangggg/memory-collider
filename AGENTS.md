# AGENTS.md — Execution Guardrails for Memory Collider

> **Every coding agent (Claude Code, Codex, OpenCode, OMP, Cursor, Alma, etc.) MUST read this file before proposing plans, opening PRs, or writing code.**
>
> Memory Collider shipped a solid safety/lifecycle floor in `v0.5.52` and the full graph/retro/OKF/evolution suite in `v0.6.0`. In `v0.7`, upstream tools (Nowledge Mem v0.9 Background Intelligence, Claude Code auto-memory, native Cursor/Codex rules) already cover generic history-to-rule drafting. This file keeps every agent focused on the **one falsifiable bet**: proving real rework reduction first, with zero-Mem cold start and low-friction in-flow trials.

---

## 1. Mission & North Star (Read This First)

Memory Collider is **NOT** a second memory system, **NOT** a static skill marketplace, and **NOT** a generic rule-drafting bot.

**`v0.7` Core Positioning:** From user-authorized real work materials, find **the one most worthwhile step to change** in the next recurring task, let the user **try it once** (`只试这次`), and use **actual rework reduction vs. plain AI retro** to decide whether to keep it.

- **Primary Bet (`v0.7` P0/P1):** Zero-Mem-First narrow `retro` core (single verifiable next-step card) → blind paired rework-reduction validation (`P0-1a` dogfooding → `P0-1b` external users) → single-host read-only MCP with in-chat "try once" trial.
- **Optional / Advanced (Downgraded from Mandatory):** Nowledge Mem read-only graph enrichment (`communities`, `crystals`, `bridges`, `evolves`), `collider synthesize`, full multi-section `retro --full` / pack triage, and three-way upstream evolution.
- **Frozen:** New `Subgraph OKF` features, full-catalog `audit` rotation, new trace adapters, bulk pack install flows, heavy desktop app / dashboard, and background cron rule suggestions.

- Full specification: [`docs/NORTH_STAR.md`](docs/NORTH_STAR.md)
- Active work queue: [`docs/ROADMAP.md`](docs/ROADMAP.md)
- Archived histories: [`docs/archive/ROADMAP-v0.6.md`](docs/archive/ROADMAP-v0.6.md) · [`docs/archive/v0.5-drift-audit.md`](docs/archive/v0.5-drift-audit.md)

---

## 2. Mandatory Reading Order

Before starting non-trivial work, read in this exact order:

1. `AGENTS.md` (this file — hard guardrails & stop rules)
2. [`docs/NORTH_STAR.md`](docs/NORTH_STAR.md) (`v0.7` positioning, capability re-tiering, Zero-Mem-First design, metrics)
3. [`docs/ROADMAP.md`](docs/ROADMAP.md) (active `v0.7` P0/P1/P2 milestones, acceptance criteria, and stop-loss gates)
4. [`CONTRIBUTING.md`](CONTRIBUTING.md) (engineering invariants and test gates)

---

## 3. Architectural Division of Labor (Do Not Duplicate Upstream/Downstream Tools)

| Layer | Owner | Owns | Does **NOT** Own |
|---|---|---|---|
| **Memory & Knowledge Graph** | Nowledge Mem *(optional enrichment)* | Thread capture, entity/relation graph, community clustering, crystals, native background skill/rule drafts | Mandatory first-run dependency for Collider, blind rework-reduction trials, cross-host transactional rollback |
| **Evidence-Gated Single-Step Upgrade** | **Memory Collider** | Zero-Mem-First `retro` core (`evidence → single verifiable step`), privacy/L1-L2 redaction & budget gates, "try once" trial loop, transactional multi-target compile & rollback once a step is verified | Raw memory storage, flat preference/rule harvesting, background cron rule-spam, heavy UI before PMF |
| **Execution Runtime** | Coding Harnesses (Claude Code, Cursor, Codex, OpenCode, OMP, Alma) | Session execution, native auto-memory, repo-scoped rules, connector UI | Cross-host evidence-backed verification and transactional rollback |

**Rule of thumb:** Do not build features that merely re-summarize user history into draft rules — Nowledge Mem v0.9 and Claude Code auto-memory already do that. Every `v0.7` change must tighten evidence quality, cut first-run friction (without requiring Mem), or measure actual rework reduction.

---

## 4. Pre-Work Alignment Gate (Answer Before Coding)

Before creating a branch or editing code, verify all four questions:

1. **Milestone & Gate Link**: Which `⏳ open` block in [`docs/ROADMAP.md`](docs/ROADMAP.md) does this directly advance, and have all prerequisite kill-gates (`P0-1a` before `P0-1b`; `P0-1b` + `P0-2` before `P1`) been met?
   - If none (or prerequisite gate is unpassed): **STOP and ask the maintainer** instead of building ahead of proof.
2. **Zero-Mem & Single-Core Check**: Does this work cleanly **without** Nowledge Mem, and does it reuse the converged `internal/retro` core rather than creating a parallel pipeline?
3. **Freeze Boundary Check**: Does this stay completely clear of frozen tracks (`Subgraph OKF` new features, full-catalog `audit` rotation, new trace adapters, heavy desktop UI, background cron suggestions, v0.5 peripheral polish)?
4. **Rework-Reduction Check**: How will you verify actual behavior change and net rework reduction (including reading/verification/adoption overhead), not just report readability, graph call counts, or unit mocks?

---

## 5. Hard Stop Rules (Explicitly Forbidden)

- **⛔ Do NOT build P1/P2 UI, MCP expansion, or new adapters before P0 blind rework-reduction passes.**
  New commands, MCP wiring, or doc polish never substitute for beating plain AI retro on actual rework time.
- **⛔ Do NOT create a parallel `try` pipeline alongside `retro`.**
  Keep a single `evidence → suggestion` core in `internal/retro`: default `collider retro` is zero-config single-step; multi-section reports and pack triage live behind explicit `--full`.
- **⛔ Do NOT resume frozen tracks without explicit maintainer re-approval.**
  Frozen: `Subgraph OKF` new features, full-catalog `audit` rotation / `unobserved` auto-pruning, new trace adapters, bulk pack triage/install, heavy desktop app, background cron suggestions, and the `v0.5.21–v0.5.52` micro-maintenance loop.
- **⛔ Do NOT bulk-compile subscribed external packs into agent targets.**
  External methodology packs remain `role: benchmark` (read-only, statically scanned via `internal/upstream/scan.go`, never compiled into targets).
- **⛔ Do NOT ignore manual-invocation semantics or pack dependency graphs.**
  Skills declaring `disable-model-invocation: true` must never be inverted into always-on rules, misclassified as `trigger_mismatch`, or auto-pruned as `unobserved`. For recurring failures, escalate structurally (**Architecture → Types → Lint → Test → Prose Rule**).
- **⛔ Do NOT expand flat `trial harvest` into global `user-preferences/SKILL.md` or auto-persist unverified rules.**
  Default mode makes **0 persistent writes**; persistence requires explicit user confirmation after a verified trial.
- **⛔ Do NOT weaken existing v0.5/v0.6 safety and privacy invariants.**
  Keep all of the following strictly intact:
  - Fail-closed privacy gates (`privacy_spaces`, `known_projects`, and `TestProductionNeverDiscardsAPrivacyDecision` — register any new privacy predicate there).
  - L1/L2 redaction before any remote LLM call **and before any MCP payload returned to a remote host**.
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
