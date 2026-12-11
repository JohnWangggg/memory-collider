# Sample Outputs (Sanitized)

Below are sanitized excerpts from real runs of `collider retro --upstream` and `collider synthesize`. Project names, paths, session UUIDs, and graph IDs have been replaced with generic placeholders.

---

## 1. `collider retro --upstream superpowers --space default --days 7`

Instead of blindly installing all 15 skills from an external pack, `collider retro` inspects recent real sessions (**including smooth, zero-error sessions**), triages every external skill into four buckets, and surfaces only evidence-backed workflow gaps and structural escalation candidates.

```markdown
# Upstream Pack Onboarding Triage (`superpowers`)

- Sessions analyzed: 13 (13 smooth / zero-error)
- External benchmarks: 15 scanned, 15 clean
- Redaction: 1 sensitive span(s) masked before LLM call

## Upstream Pack Onboarding Triage

- `brainstorming` -> `high_value_gap_pilot`: Design comparison and implementation are compressed into one turn with no reviewable design doc; low-cost pilot candidate.
- `test-driven-development` -> `high_value_gap_pilot`: Test coverage is growing, but the order is "edit code -> run failing regression -> patch assertions"; piloting red-green-refactor yields verifiable pre-change failure evidence.
- `writing-plans` -> `high_value_gap_pilot`: Phased plans exist, but miss explicit per-task interfaces, target files, and proving tests.
- `systematic-debugging` -> `already_internalized`: Failures are already diagnosed layer-by-layer with post-fix verification rather than guesswork.
- `verification-before-completion` -> `already_internalized`: Metrics and completion claims already require explicit denominators and executable evidence.
- `executing-plans` -> `heavy_needs_adaptation`: Assumes custom workspace ledger scripts that would duplicate existing repo conventions.
- `diagnosing-superpowers` -> `not_applicable`: Targets upstream bug-report transcripts specific to the benchmark pack itself.

## 1. Structural Workflow Gaps

### 1. Tests follow implementation instead of preceding it
- **Local habit:** Behavior or UI labels are changed first; broken assertions are discovered only when regression tests turn red afterward.
- **Benchmark (`test-driven-development`):** "NO PRODUCTION CODE WITHOUT A FAILING TEST FIRST"
- **Contrast:** The benchmark requires a failing assertion proving the new behavior before writing production code. Fixing stale tests after implementation cannot prove the test actually exercises the new contract.
- **Impact:** Writing one failing executable check per behavior change leaves machine-verifiable before/after proof.
- **Local evidence:**
  - `community:comm-ui-app` — UI tests still looked up renamed tab labels (13/13 failed) and were updated after the UI change.
  - `thread:session-04` — Two regressions fixed and committed after initial implementation.

## 2. Structural Escalation Candidates

- `project:repo-cli` -> escalate to `lint`: Add a repo-level pre-commit / CI lint check that fails when scripts invoke internal Python modules directly instead of the canonical CLI wrapper, instead of repeating prose reminders.
- `webapp-testing` -> escalate to `lint`: Ban bare `wait_for_timeout(<ms>)` in Playwright suites unless explicitly annotated with `# justify:`; require `wait_for_selector(...)` or explicit conditions.

## 3. Optional Follow-Up Actions

- **pilot_benchmark** `test-driven-development` (`collider adopt superpowers/test-driven-development`)
- **pilot_benchmark** `brainstorming` (`collider adopt superpowers/brainstorming`)
```

---

## 2. `collider synthesize --space default --min-projects 2 --adopt`

`collider synthesize` reads high-order graph structures (`communities`, `crystals`, `bridges`) and promotes only principles proven across **≥2 independent projects**, while rejecting project-private leakage.

```markdown
# Cross-Project Methodology Synthesis (`default`)

- Graph snapshot: 15 communities, 4 crystals, 10 bridges
- Gate: min 2 distinct projects/communities; 6 global candidate(s), 0 project-scoped, 0 rejected

## Global Candidates (excerpt)

### 1. Dry-run, backup, apply, revalidate (`reversible-bulk-migration`)

For bulk migrations or reclassifications, preview the full plan, retain a complete backup of the old state, write into a fresh target, and rerun the same validator before declaring success.

**Triggers:**
- When bulk reclassifying or migrating records/packages across directories or categories
- When an operation can overwrite, delete, or silently break existing artifacts

**Hard Checks:**
- Dry-run mode emits a complete report before any apply.
- Apply mode backs up the entire old directory and writes into a fresh target.
- Backup directories are excluded from scans and cleanup.
- Post-apply validation reruns the same validator and records pass/fail status.

**Provenance (2):**
- `community:comm-data-pipeline`: Dry-run/apply modes with category preview and post-apply revalidation.
- `community:comm-rule-registry`: Dated full-retention backup directory, scanner exclusion, and collision-free report names.

### 2. Config sidecars stop at the file boundary (`file-only-config-sidecar`)

Automated config repair or rule injection should mutate only owned files, mark when a host reload is required, preserve rollback, and avoid starting/stopping or UI-automating the host application.

**Provenance (2):**
- `community:comm-host-bridge`: Sidecar mutations stay within owned files and report restart-required.
- `community:comm-sync-daemon`: File-level rollback preserved without killing or UI-driving the host app.
```

Every adopted skill is written transactionally under one rollback stamp:

```text
adopted 6 synthesized skill(s) (stamp 20261209T094853Z)
targets:
  create  claude_code        ~/.claude/skills/reversible-bulk-migration/SKILL.md
  create  agents_standard    ~/.agents/skills/reversible-bulk-migration/SKILL.md
  ...
```
