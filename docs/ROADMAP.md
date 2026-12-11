# Roadmap and Work Backlog (`v0.7` — Prove Rework Reduction First)

> **STOP AND READ FIRST:** [`AGENTS.md`](../AGENTS.md) · [`docs/NORTH_STAR.md`](NORTH_STAR.md) · [`v0.6 Roadmap (archived)`](archive/ROADMAP-v0.6.md) · [`v0.5 Drift Audit (archived)`](archive/v0.5-drift-audit.md)
>
> **Previous Operating Logs:** [`v0.6.0 (archived)`](archive/ROADMAP-v0.6.md) · [`v0.5.21–v0.5.52 (archived)`](archive/ROADMAP-v0.5.md)

---

## Where the Project Stands (`v0.6.0` → `v0.7` Pivot)

- **Baseline:** `v0.6.0` shipped all 8 planned milestones (Nowledge Mem graph adapter, `collider synthesize`, `collider retro`, benchmark-only subscriptions & manual-invocation protection, pack dependency/portability analysis, `collider subgraph`, value-quality eval suite, and graph-aware three-way evolution), plus post-release P0 fix `fix(audit): reindex rules globally across skills` (`PR #123`).
- **Why `v0.7` pivots:** Upstream tools (**Nowledge Mem v0.9 Background Intelligence** with 3-day `Skill/Rule suggestions`, **Claude Code auto-memory**, native **Cursor Rules** / **Codex `AGENTS.md`**) now cover generic history-to-rule drafting. Meanwhile, requiring Nowledge Mem and CLI workflows locks adoption inside a tiny geek niche.
- **Core `v0.7` Rule (Non-Negotiable):** Before building UI, MCP connectors, or new adapters, **prove on blind paired real tasks that Memory Collider reduces actual rework more than plain AI retro** (same model, same inputs, same rubric, counting read/verify/adopt overhead).
- **Release Gate for `v0.7`:** Must ship at least one reproducible non-Mem rework-reduction case and pass the P0 blind comparison gate. New commands, MCP wiring, or doc rewrites do **not** substitute for measured rework reduction.

## Frozen / Parked Tracks (Do Not Resume Without Explicit Maintainer Re-Approval)

- **`Subgraph OKF` new features:** Keep existing commands, compatibility, and security fixes; freeze new export/diff/exchange features until real user pull exists.
- **Full-catalog `audit` rotation & `unobserved` auto-pruning:** Keep targeted diagnostics and fix `unassessed / not_applicable / assessed_unobserved` taxonomy; stop scanning hundreds of unrelated rules on a timer.
- **Heavy desktop app / standalone dashboard / background cron suggestion loops:** Do not build before P0 + P1 prove in-flow rework reduction.
- **New trace adapters & bulk pack triage/install flows:** Frozen during `v0.7` P0/P1.
- **v0.5.x peripheral micro-maintenance loop:** Remains frozen unless a reproducible P0 crash, privacy regression, or data-loss bug blocks `v0.7`.

## Dropped from Default Path (Retained Only as Explicit Opt-In / Legacy Compatibility)

- **Flat global preference harvesting (`trial harvest` into global `user-preferences/SKILL.md`)**
- **Auto-generating and persisting skills/rules without a "try once" verification step**
- **Treating graph API call counts, report length, or subjective approval as product value**
- **Graph-First mandatory onboarding & `collider synthesize` as default entry** (demoted to optional advanced commands; keep read-only Mem adapter intact)

---

## P0 — Blind Rework-Reduction Validation (`P0-1a` Dogfooding → `P0-1b` External Users)  ⏳ open

**Problem.** `v0.6.0` passed mock and structural value-evals, but we still lack real-world paired evidence that Collider's evidence-gated single-step suggestion beats simply pasting the same sessions into a plain AI retro. Building MCP or UI before proving this risks lowering installation friction for a commodity feature.

**Scope.**
- Lock baseline rules **before** running any trial: identical model, identical authorized source materials, identical rubric, identical output length budget and timing, blind card labeling and blind artifact scoring, counting reading/verification/adoption time in total cost.
- **`P0-1a` — Maintainer Dogfooding Kill-Gate (1 week, runs in parallel with P0-2):**
  - Run 3–5 real recurring task pairs from recent work comparing Collider's evidence-gated single-step card vs. plain AI retro card (both sides allowed to emit silence when evidence is weak).
  - Record observable step changes and actual rework minutes (only rework caused by omissions or errors, excluding new scope).
- **`P0-1b` — External User Blind Validation (starts ONLY if `P0-1a` passes):**
  - Recruit 3–6 users who repeat a similar task within a week (**at least half without Nowledge Mem**).
  - Each user completes 2 comparable real tasks in randomized order (Collider card vs. plain AI retro card); native host memory stays at everyday settings; for Mem users, also record whether native Mem suggestions already covered the same step.

**Acceptance.**
- **`P0-1a` Gate:** Collider outperforms plain AI retro on net rework reduction with observable step execution in the majority of pairs; otherwise **STOP immediately** — do not launch `P0-1b`, MCP, or UI.
- **`P0-1b` Gate (target 6 pairs):** At least **4/6** users experience less rework under Collider, median paired rework minutes are **≥20% lower** than plain AI retro, **≥3/6** show verifiable step changes in logs/revisions, and output quality does not regress.
- **Stop-Loss:** Missing any threshold halts P1/P2 entry work and triggers root-cause diagnosis (evidence quality vs. action specificity vs. timing). Incomplete samples count as unverified, never passed.

**Status (`2026-12-11` — `P0-1a` Run 1: `No-Go`, Expansion Paused / Standby).**
- **Measured Result (frozen binary `86b53fb`, local `qwen2.5:7b-instruct-q4_K_M`, `rework-v1`, 3 paired tasks / 6 instances, `0` privacy violations):** Paired net rework deltas (`Δ = Control − Collider`) were `-0.05 min` (P1, loss), `+0.07 min` (P2, win), and `0.00 min` (P3, tie) — **1/3 wins, median `Δ = 0.00 min`**, failing the pre-registered majority-win and `median Δ > 0` kill-gate.
- **Sample Limitation (Ceiling Effect):** All 6 instances were lightweight AI-executed tasks (`0.33–0.75 min` each) with `0.00 min` baseline rework across every run, reducing `Δ` to card-reading jitter rather than testing mid-task rework reduction. Although independent blind quality grading favored Collider (`5/5, 5/5, 4/5` vs. Control `4/5, 4/5, 4/5`, and Collider avoided Control's overfitted action in P3), quality parity/advantage does **not** substitute for the net rework-reduction gate.
- **Disposition & Frozen Scope:** Strictly recorded as **`No-Go`**. New `v0.7` feature expansion is **paused (standby)**; `P0-1b`, MCP, desktop UI, and all previously frozen tracks remain frozen.
- **Re-Entry Condition (`P0-1a-r2`):** Do not prep a rerun now. Re-open only with a fresh pre-registered `P0-1a-r2` protocol once the maintainer has accumulated **≥3 human-executed recurring task pairs** where each instance takes **≥20 minutes** and realistically exhibits mid-task rework.
- **Public-PR Counterfactual Screening & Convertibility Stop-Loss (`2026-12-11` — Maintenance / Standby Confirmed):**
  - **7B Local Screening (`qwen2.5:7b-instruct-q4_K_M`, 4 public `cli/cli` & `prometheus/prometheus` high-rework PR pairs):** Before `PR #130`, Collider parroted `rework-v1` rubric lines verbatim on **4/4** pairs. After `PR #130` (`stepParrotsRubric` gate), **5/5** runs (4 single-PR + 1 multi-PR) cleanly downgraded to honest `insufficient_evidence` silence (`0` noise cards), confirming deterministic anti-fluff safety while showing a 7B model cannot reliably generalize non-overfitted steps.
  - **Strong-Model Counterfactual Blind Screening (`PR #130` & `PR #131` with expanded review-pushback spans, 2 rounds / 10 paired trials against a 15-line plain AI retro prompt on the same model):** Combined blind scoreboard was **3 wins · 4 losses · 3 ties** (with both arms hitting the held-out unsupported-host rework on the 3-PR multi-session case). Single-step prose retro + rubric gating alone does not create a decisive moat over a frontier model with a short prompt.
  - **Deterministic Check Convertibility Gate (`Path B` vs. `Path C`):** Across **8** un-cherry-picked accepted review-pushback threads from `cli/cli` and `prometheus/prometheus` (and **12** including held-out PR B pushbacks), only **1/8 (12.5%)** — or **2/12 (16.7%)** combined — could be expressed as a generalizable static lint/hook without high false positives, falling well below the pre-registered **30%** convertibility threshold; **>83%** were semantic/domain/concurrency/doc issues (over half already caught live on-PR by automated AI PR reviewers).
  - **Final Disposition:** Keep the repository in **Maintenance / Standby** (`Path C`). Freeze speculative `v0.7` feature expansion (including lint-generation prototypes, MCP expansion, and UI); retain the verified `v0.6` / `v0.7` safety foundation (`internal/redact`, fail-closed privacy gates, verbatim citation verification, structured `patch_ops`, and transactional `history/<stamp>/manifest.json` rollback) as reusable engineering primitives.

---

## P0 — Zero-Mem-First Narrow Entry (Converged `retro` Core)  ⏳ open

**Problem.** Today `collider retro` can accept an empty `GraphSnapshot` and `--sessions`, but still requires `loadConfig`, checks `collision_engine`, loads benchmark caches/skills/audit signals by default, and relies on `summarizeThreadForRetro` (which keeps only the first user message and last assistant message, often dropping the middle steps where rework actually happened). Meanwhile `internal/retro/gate.go` verifies ID existence rather than verbatim quote integrity and independent-event provenance.

**Scope.**
- **Single Core Implementation (runs in parallel with `P0-1a`):** Do NOT create a parallel pipeline. Converge on `internal/retro` so `collider retro` defaults to a **zero-config, single-step mode**, while v0.6's full multi-section report and 4-bucket pack triage move behind explicit `--full`.
- **Explicit, Least-Privilege Inputs:** Support `--input <file>` and `--stdin` (exported chat, before/after revisions, review feedback) plus an explicit current-project session option via `internal/trace`. Never recursively scan disks, crawl cross-project history, or pre-sync packs by default. Ship one version-pinned, traceable short rubric for the initial task type.
- **Evidence & Output Contract:**
  - Upgrade session summarization to preserve middle-of-thread rework/revision spans rather than only head/tail excerpts.
  - Tighten citation verification so quotes are checked against actual source text and a thread + its derived Crystal cannot masquerade as two independent pieces of evidence.
  - Emit **at most one card**: *what step to change / why (with verbatim evidence) / how to judge if it helped*. Explicitly distinguish `insufficient_evidence`, `blocked_by_privacy`, and `no_worthwhile_change`.
- **Execution, Privacy & Optional Mem Enrichment:**
  - Without a configured model, allow previewing the exact input scope without pretending to generate offline suggestions; generation runs via an explicit local runner or user-approved gateway.
  - Enforce the same fail-closed privacy gate, L1/L2 redaction, and budget checks across exported files, pasted input, and Mem data. Zero persistent writes to skills/rules/memory by default.
  - Keep Nowledge Mem as an explicit opt-in enrichment (`space`-scoped, preserving separate `source / project / space` boundaries so local evidence is never silently dropped). When Mem is unavailable or blocked, report what was omitted instead of claiming "no gaps found".

**Acceptance.**
- **≥8/10** non-Mem users reach a verifiable single-step card (or understand why silence was returned) within **3 minutes** of installing the entry.
- Key evidence from `P0-1` cases replays deterministically end-to-end with verbatim citation checks.
- **0** unauthorized reads, remote egress violations, or unintended persistent writes; `make check`, `make cross`, `scripts/check_public_hygiene.sh`, and `git diff --check` pass.
- **Stop-Loss:** If one iteration still fails the 3-minute bar, narrow to a single explicit input format rather than adding adapters; any privacy red-line violation blocks release immediately.

---

## P1 — Single-Host Read-Only MCP & In-Chat "Try Once" Card  ⏳ open

**Problem.** Even a clean zero-Mem CLI is still a terminal tool. Non-technical and busy users will not switch windows or manage rule files; the suggestion must appear inside their existing conversation with a one-click or one-phrase low-commitment trial.

**Scope.**
- **Gated on `P0-1b` and `P0-2` passing.**
- Reuse `internal/cli/mcp.go` (stdio) and the exact same `evidence → suggestion` core from `internal/retro` — do not duplicate CLI assembly logic or expose write tools on first run.
- Add **one read-only suggestion tool** targeting a single host that supports UI-installable connectors and explicit user authorization (hand-editing MCP JSON does not count as non-geek cold start).
- Treat every MCP payload returned to a remote host as **remote egress** subject to the same fail-closed privacy gate and L1/L2 redaction.
- Support the **"Try Once" (`只试这次`)** contract: after user confirmation, the single-step check applies only to the current task and expires on completion with **0 persistent writes** to native memory or rule files. Skipping ends the prompt without nagging.
- Only after verified benefit may the user explicitly confirm **"keep in this project"**, reusing existing transactional `preview` / `apply` / `rollback`.

**Acceptance.**
- **≥8/10** target users complete connector setup and first trial without opening a Terminal.
- **≥5/10** actually execute the suggested step on their next real task.
- **0** unrequested persistent writes or cross-task leakage.
- **Stop-Loss:** If setup still requires hand-editing JSON, installing a CLI, or operator hand-holding, stop expanding hosts. If users click accept without changing behavior, revisit value quality — do not build a desktop app.

---

## P2 — Optional Task-Boundary Hook (Opt-In Reminder)  ⏳ open

**Problem.** Even when users like the in-chat card, they may forget to invoke it before starting a recurring task.

**Scope.**
- Strictly opt-in and gated on `P1` proving real usage.
- Trigger at a natural task boundary by passing only a minimal reference or prompt entry — **never** capture full logs, **never** block host execution, **never** run background scoring, and **never** require restarting the host.
- If the host does not support lightweight hooks cleanly, keep manual invocation.

**Acceptance.**
- Across **≥30** eligible tasks, actual step-execution rate increases by **≥15 percentage points** vs. explicit MCP invocation.
- Maximum **1** prompt per task; false-trigger rate **≤10%**; zero host blocking.
- **Stop-Loss:** No net lift, excessive interruption, or need for broader read permissions → **drop Hook** and keep manual in-chat invocation.

---

## P2 — Verified Practice Persistence & Cross-Host Portability  ⏳ open

**Problem.** Cross-host compilation (`canonical/` → `.claude/skills`, `.agents/skills`, `.cursor/rules`, `AGENTS.md`) is only an infrastructure moat if real users actively need a *verified* practice to travel across hosts without losing evidence, scope, trigger semantics, or rollback safety.

**Scope.**
- Reuse existing transactional compile, preserve-zone, and `history/<stamp>/manifest.json` rollback machinery — do not expand compiler targets speculatively.
- Prove end-to-end portability for a single verified practice across two real hosts, keeping evidence links, scope, manual-invocation semantics, and clean rollback intact.

**Acceptance.**
- At least **3** real users actively request carrying the same verified practice across two real hosts.
- Verified on both hosts: evidence stays traceable, scope and trigger semantics stay intact, rollback succeeds cleanly without clobbering user edits, and maintenance effort is lower than editing two native rule sets separately.
- **Stop-Loss:** No real dual-host pull, or compatibility requires widening trigger scope → do not expand compiler; keep single-host native persistence.

---

## How an Execution Turn Works in `v0.7`

1. Read [`AGENTS.md`](../AGENTS.md), [`docs/NORTH_STAR.md`](NORTH_STAR.md), and [`docs/ROADMAP.md`](ROADMAP.md), and pass the **4-question Pre-Work Alignment Gate**.
2. Check actual repo state (`git status`, `git log -5`, `git tag --sort=-v:refname | head -3`) — never assume state from prose.
3. Pick the highest-priority `⏳ open` block above (`P0` → `P1` → `P2`). Never start `P1` before `P0-1b` and `P0-2` pass; never start `P0-1b` before `P0-1a` passes.
4. Implement in vertical, verifiable slices with regression tests and reverse-verified safety/value gates.
5. Run the full verification gate (clear `TMPDIR` on macOS if it sits under `/Users`):
   ```bash
   make check
   make cross
   ./scripts/check_public_hygiene.sh
   git diff --check
   ```
6. Update `docs/reference.zh.md` and `docs/reference.en.md` for any CLI/flag additions, refresh `docs/spec-versions.json` when due, and tick a completed block here with `✅ shipped x.y.z` (or `⛔ abandoned` with `**Conclusion.**` and ≥60 words) only after measured acceptance checks pass.

## Definition of Done (`v0.7`)

`P0-1a`, `P0-1b`, and `P0-2` pass their measured rework-reduction and zero-Mem cold-start gates (with at least one reproducible non-Mem rework-reduction case), `P1` ships and passes in-flow adoption checks (or is explicitly `⛔ abandoned` with empirical evidence), `make check` / `make cross` / `scripts/check_public_hygiene.sh` are green, and every frozen track stays frozen unless explicitly re-approved.
