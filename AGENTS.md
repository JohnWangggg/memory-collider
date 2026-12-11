# AGENTS.md — Execution Guardrails for Memory Collider

> **Every coding agent (Claude Code, Codex, OpenCode, OMP, Cursor, Alma, etc.) MUST read this file before proposing plans, opening PRs, or writing code.**
>
> Inward-only memory and self-retro tools (**Nowledge Mem v0.9** self-retro drafts, **`deja-vu`** local session log search, Claude Code auto-memory, and plain AI prompts) only look **inward** at a user's own past. Memory Collider exists to break that **local-optimum trap** by colliding **external expert methodology packs** against your **local rules** and **real work traces** — with fail-closed privacy, verbatim evidence, and transactional rollback.

---

## 1. Mission & North Star (Read This First)

Memory Collider is **NOT** a second memory store, **NOT** a dumb static skill marketplace that bulk-installs Markdown, and **NOT** an inward-only generic AI retro prompt.

**Core Positioning:** An **evidence-based external methodology collider** that breaks the personal memory local-optimum trap:
- **Outward × Inward Collision (`Upstream` × `Local Override` × `Real Traces`):** Subscribe to curated external skill/methodology packs (or peer **Subgraph OKF** bundles), scan them statically for prompt-injection/privilege risks, and collide them against your real cross-tool traces + optional Nowledge Mem graph context.
- **4-Bucket Progressive Pack Triage:** Never blindly dump 50 external skills into your agent. Classify each external skill against your actual behavior into `already_internalized`, `high_value_gap_pilot`, `heavy_needs_adaptation`, or `not_applicable` — backed by verbatim local evidence.
- **Upstream-Aware Three-Way Evolution & Subgraph OKF:** When upstream methodologies evolve, run three-way diffs (Upstream + Local Override + Real Threads) so you adopt new ideas without overwriting local constraints; export/diff domain **Subgraph OKF** bundles as portable Harness Adapters.
- **Empirical Lesson Locked In (`2026-12-11`):** Inward-only single-step prose retro (without external benchmark packs) tied/lost `3–4–3` against a 15-line plain AI prompt on frontier models, and generic review-to-static-lint convertibility measured only `12.5%–16.7%`. **Do NOT drift back into inward-only self-retro or speculative lint generators.**

- Full specification: [`docs/NORTH_STAR.md`](docs/NORTH_STAR.md)
- Active work queue: [`docs/ROADMAP.md`](docs/ROADMAP.md)
- Archived histories: [`docs/archive/ROADMAP-v0.6.md`](docs/archive/ROADMAP-v0.6.md) · [`docs/archive/v0.5-drift-audit.md`](docs/archive/v0.5-drift-audit.md)

---

## 2. Mandatory Reading Order

Before starting non-trivial work, read in this exact order:

1. `AGENTS.md` (this file — hard guardrails & stop rules)
2. [`docs/NORTH_STAR.md`](docs/NORTH_STAR.md) (external collision positioning, architectural division of labor, invariants)
3. [`docs/ROADMAP.md`](docs/ROADMAP.md) (active `v0.7` external-collision milestones & abandoned hypotheses)
4. [`CONTRIBUTING.md`](CONTRIBUTING.md) (engineering invariants and test gates)

---

## 3. Architectural Division of Labor (Do Not Duplicate Upstream/Downstream Tools)

| Layer | Owner | Owns | Does **NOT** Own |
|---|---|---|---|
| **Long-Term Knowledge Graph** | Nowledge Mem *(optional, high-leverage enrichment)* | Cross-app capture, entity/relation graph, community clustering, crystals, working memory, inward self-retro drafts | External upstream methodology benchmarking, 4-bucket pack triage, upstream-aware three-way skill merge, cross-host transactional compile/rollback |
| **Raw Local Session Index** | Local Trace Stores / `deja-vu` *(optional input)* | Fast local session log lookup, line blame, pre-commit restore, agent handoff | External methodology collision, pack security scanning, evidence-gated skill evolution |
| **External Methodology Collider** | **Memory Collider** | Multi-source upstream subscription & security scan, **4-bucket progressive pack triage**, **Upstream × Local × Traces three-way collision & evolution**, **Subgraph OKF** export/diff, fail-closed privacy/L1-L2 redaction, transactional multi-target compile & rollback | Competing as a raw memory database, inward-only generic AI retro without external benchmarks, background cron rule-spam, unverified bulk pack installation |
| **Execution Runtime** | Coding Harnesses (Claude Code, Cursor, Codex, OpenCode, OMP, Alma) | Session execution, native auto-memory, repo-scoped rules | Cross-host external benchmark triage and transactional rollback |

**Rule of thumb:** Never rebuild inward-only memory search (`deja-vu`) or inward-only self-retro drafts (`Nowledge Mem v0.9` / plain 15-line AI prompts). Every change must strengthen **outward × inward collision quality**, **real-world upstream pack compatibility**, **three-way upstream evolution**, **Subgraph OKF portability**, or **privacy/rollback ergonomics**.

---

## 4. Pre-Work Alignment Gate (Answer Before Coding)

Before creating a branch or editing code, verify all four questions:

1. **Milestone Link:** Which `⏳ open` block in [`docs/ROADMAP.md`](docs/ROADMAP.md) does this directly advance? If none (or if it revives an `⛔ abandoned` track): **STOP and ask the maintainer**.
2. **Outward-Collision Check:** Does this improve external benchmark pack ingestion/triage, three-way collision/evolution, Subgraph OKF portability, or shared privacy/rollback safety — rather than inward-only generic retro?
3. **Freeze Boundary Check:** Does this stay clear of frozen tracks (full-catalog `audit` rotation / `unobserved` auto-pruning, heavy standalone desktop app, background cron rule-spam, flat global preference harvesting)?
4. **Real-Pack Verification Check:** How will you verify this against real external skill packs and real (sanitized/fixture) traces rather than synthetic mocks alone?

---

## 5. Hard Stop Rules (Explicitly Forbidden)

- **⛔ Do NOT revive `⛔ abandoned` tracks without new falsifying evidence.**
  Specifically retired (`2026-12-11`): inward-only single-step prose retro without external benchmark packs (`3–4–3` vs. plain 15-line AI prompt) and automated static-lint generation from raw PR comments (`12.5%–16.7%` convertibility).
- **⛔ Do NOT bulk-compile subscribed external packs into agent targets.**
  External methodology packs remain `role: benchmark` (read-only, statically scanned via `internal/upstream/scan.go`, triaged into 4 buckets, adopted selectively via `collider adopt` / `collider apply`).
- **⛔ Do NOT ignore manual-invocation semantics or pack dependency graphs.**
  Skills declaring `disable-model-invocation: true` must never be inverted into always-on rules, misclassified as `trigger_mismatch`, or auto-pruned as `unobserved`. For recurring failures, escalate structurally (**Architecture → Types → Lint → Test → Prose Rule**).
- **⛔ Do NOT expand flat `trial harvest` into global `user-preferences/SKILL.md` or auto-persist unverified rules.**
  Persistence requires explicit user review and transactional `apply` with `history/<stamp>/manifest.json` rollback.
- **⛔ Do NOT weaken existing v0.5/v0.6/v0.7 safety and privacy invariants.**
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
