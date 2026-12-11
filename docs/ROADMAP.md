# Roadmap and Work Backlog (`v0.7` — External Methodology Collision)

> **STOP AND READ FIRST:** [`AGENTS.md`](../AGENTS.md) · [`docs/NORTH_STAR.md`](NORTH_STAR.md) · [`v0.6 Roadmap (archived)`](archive/ROADMAP-v0.6.md) · [`v0.5 Drift Audit (archived)`](archive/v0.5-drift-audit.md)
>
> **Previous Operating Logs:** [`v0.6.0 (archived)`](archive/ROADMAP-v0.6.md) · [`v0.5.21–v0.5.52 (archived)`](archive/ROADMAP-v0.5.md)

---

## Where the Project Stands (`v0.6.0` → `v0.7` Re-Alignment)

- **Baseline:** `v0.6.0` shipped the full external-collision engine (multi-source upstream sync & static security scanner, Nowledge Mem graph adapter, `collider collide`, `collider retro --full` 4-bucket pack triage, `collider subgraph` OKF export/diff, transactional multi-target `apply`/`rollback`, and three-way upstream evolution).
- **What `v0.7` Tested and Learned (`2026-12-11`):** Early `v0.7` (`PR #124–#132`) temporarily pivoted away from external methodology packs to test an **inward-only Zero-Mem single-step prose retro** (and separately audited converting raw PR comments into static lints). Rigorous blind screening empirically falsified both inward-only bets (`3–4–3` vs. a 15-line plain AI prompt on frontier models; `12.5%–16.7%` static-lint convertibility). Meanwhile, live dogfooding of `v0.6`'s **external pack 4-bucket triage** (`superpowers`, `trailofbits-security`) against real sessions + Nowledge Mem graph delivered concrete, non-obvious blind-spot triage that neither plain AI prompts nor inward-only memory tools (`Nowledge Mem v0.9`, `deja-vu`) replicate.
- **Re-Aligned `v0.7.0` Shipped (`2026-12-11`):** Retired the inward-only standalone retro thesis cleanly (`⛔ abandoned` below), kept its safety/UX improvements (`PR #125`, `#126`, `#130`, `#131`), and shipped all three re-aligned `v0.7` External Methodology Collision milestones (`P0`–`P2`) verified against real community packs, real production traces, and clean-sandbox OKF peer round-trips.

## Frozen / Parked Tracks (Do Not Resume Without Explicit Maintainer Re-Approval)

- **Full-catalog `audit` rotation & `unobserved` auto-pruning:** Keep targeted diagnostics; stop scanning hundreds of unrelated rules on a timer.
- **Heavy standalone desktop app / dashboard / background cron rule-spam:** Keep CLI + read-only evidence views lean.
- **Flat global preference harvesting (`trial harvest` into global `user-preferences/SKILL.md`):** Dropped from default path.
- **Automated static-lint rule generation from raw PR review comments:** Retired after empirical convertibility audit measured `12.5%–16.7%` (`< 30%` stop-loss threshold).

---

## P0 — Real-World Upstream Pack Compatibility & First-Class Pack Triage UX  ✅ shipped 0.7.0

**Problem.** Live dogfooding against real community skill repositories immediately exposed a critical gap in our flagship workflow:
1. Real upstream packs such as `samber/cc-skills-golang` and `mattpocock/skills` contain nested YAML map fields inside `SKILL.md` frontmatter (e.g., structured `metadata` maps). Our strict `map[string]string` frontmatter parser rejects them, causing `collider retro --full --upstream golang-skills` to fail with `no cached benchmark skills found` even when the pack is synced on disk.
2. During the temporary inward-only `v0.7` pivot, external pack triage (`--upstream <pack>`) was tucked behind `--full`, forcing users to add boilerplate flags just to run Memory Collider's core external-collision workflow.

**Scope.**
- **Tolerant Real-World Frontmatter Parsing for External Benchmark Packs:** Update `internal/skill` / `internal/upstream` frontmatter parsing so benign nested YAML maps/lists in third-party `SKILL.md` files (while preserving strict validation for compiled canonical skills and security scanning) no longer drop entire upstream packs. Add regression fixtures modeled on real community frontmatter shapes.
- **First-Class Pack Triage Entry:** Allow `collider retro --upstream <pack>` (and `--benchmark <path>`) to route cleanly into pack triage / cognitive diff without requiring redundant `--full`, while preserving zero-config `--input` / `--stdin` single-step mode and `--json` stdout contracts.
- **Clear Sync & Cache Diagnostics:** When an upstream pack has synced files on disk that were skipped due to parse errors or security quarantine, report the exact count and reason rather than a generic `no cached benchmark skills found`.

**Acceptance.**
- All 6 real-world benchmark pack structures (`anthropic-skills`, `superpowers`, `mattpocock-skills`, `trailofbits-security`, `golang-skills`, `swiftui-pro`) parse cleanly with `0` false-positive drops on benign YAML frontmatter while keeping `internal/upstream/scan.go` security quarantine strictly intact.
- `collider retro --upstream <pack>` works directly without requiring `--full`, documented in both `docs/reference.zh.md` and `docs/reference.en.md`.
- `make check`, `make cross`, `scripts/check_public_hygiene.sh`, and `git diff --check` pass.

---

## P1 — Multi-Pack External Collision Validation & Upstream-Aware Three-Way Evolution  ✅ shipped 0.7.0

**Problem.** `retro --upstream superpowers` and `retro --upstream trailofbits-security` already produce compelling 4-bucket triage reports on real work, but we need to close the full loop from **triage → selective adoption → upstream-aware three-way evolution** when subscribed packs update.

**Scope.**
- Dogfood `high_value_gap_pilot` adoptions across at least 3 distinct external packs (`superpowers`, `trailofbits-security`, `golang-skills` / `swiftui-pro`) and document concrete before/after workflow upgrades (sanitized for public docs).
- Verify `collider sync` → upstream diff detection → `collider retro --emit-report` / `collider collide` three-way merge (`Upstream` × `Local Override` × `Real Threads`) preserves local constraints and rolls back cleanly via `history/<stamp>/manifest.json`.
- Tighten `collide` Stage 2 patch acceptance rate on real friction clusters so valid proposals are not unnecessarily rejected by overly brittle `supersedes` / rule-length checks while keeping verbatim evidence and safety gates intact.

**Acceptance.**
- At least 2 sanitized, reproducible end-to-end external pack collision + adoption + three-way update examples verified and documented.
- Three-way evolution preserves local preserve-zones and rolls back cleanly with `0` privacy/security regressions.

---

## P2 — Subgraph OKF Harness Adapters & Ecosystem Interop (`Nowledge Mem` / Local Indexes)  ✅ shipped 0.7.0

**Problem.** Individual teams and domain experts want to share scoped domain practices (not their entire memory database) as portable, anonymized **Subgraph OKF** bundles that compile across harnesses (`.claude/skills`, `.cursor/rules`, `AGENTS.md`, Nowledge Mem). Meanwhile, developers increasingly pair Nowledge Mem with fast local session indexes (such as `deja-vu`).

**Scope.**
- Polish `collider subgraph export` and `collider subgraph diff` around a real domain-slice workflow (export anonymized domain subgraph → import/collide as external benchmark pack on a clean machine → compile selectively to target harness).
- Keep Nowledge Mem as the premier read-only graph enrichment adapter, and evaluate a lightweight optional read-only adapter for standard local session indexes (only if real user demand appears, never duplicating index storage).

**Acceptance.**
- End-to-end anonymized Subgraph OKF export → peer collision → selective cross-host compile & rollback verified cleanly with `0` private data leakage.

---

## P3 — Inward-Only Single-Step Prose Retro & Automated PR-to-Lint Generation  ⛔ abandoned

**Conclusion.** Retired on `2026-12-11` after direct empirical falsification across three independent gates so future work does not repeat inward-only dead ends. First, `P0-1a` Run 1 dogfooding (`86b53fb`, `qwen2.5:7b-instruct-q4_K_M`, 3 paired tasks) returned `No-Go` (`1/3` wins, median `Δ = 0.00 min` due to ceiling effect). Second, public-PR counterfactual blind screening on `cli/cli` and `prometheus/prometheus` showed that without external benchmark packs, `qwen2.5:7b` parroted `rework-v1` rubric lines `4/4` times (cleanly silenced `5/5` after `PR #130`'s `stepParrotsRubric` gate), while on a frontier model (`group/deepseek`, 2 rounds / 10 paired trials after `PR #130` and `PR #131`) inward-only single-step Collider merely tied/lost `3 wins · 4 losses · 3 ties` against a 15-line plain AI retro prompt. Third, auditing un-cherry-picked accepted PR review pushbacks for deterministic static-lint convertibility measured only `1/8` (`12.5%`, or `2/12 = 16.7%` combined), well below the `30%` stop-loss threshold, because over `83%` of real review rework is semantic. Retaining the narrow CLI utility and its safety gates (`PR #125`, `#126`, `#130`, `#131`) is worthwhile, but inward-only retro is abandoned as a product thesis in favor of external methodology collision (`P0–P2`).

---

## How an Execution Turn Works in `v0.7`

1. Read [`AGENTS.md`](../AGENTS.md), [`docs/NORTH_STAR.md`](NORTH_STAR.md), and [`docs/ROADMAP.md`](ROADMAP.md), and pass the **4-question Pre-Work Alignment Gate**.
2. Check actual repo state (`git status`, `git log -5`, `git tag --sort=-v:refname | head -3`) — never assume state from prose.
3. Pick the highest-priority `⏳ open` block above (`P0` → `P1` → `P2`). Never revive an `⛔ abandoned` track without explicit maintainer re-approval and new falsifying evidence.
4. Implement in vertical, verifiable slices with regression tests and reverse-verified safety/value gates.
5. Run the full verification gate (clear `TMPDIR` on macOS if it sits under `/Users`):
   ```bash
   make check
   make cross
   ./scripts/check_public_hygiene.sh
   git diff --check
   ```
6. Update `docs/reference.zh.md` and `docs/reference.en.md` for any CLI/flag additions, refresh `docs/spec-versions.json` when due, and tick a completed block here with `✅ shipped x.y.z` (or `⛔ abandoned` with `**Conclusion.**` and ≥60 words) only after measured acceptance checks pass.
