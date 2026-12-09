# Memory Collider

[![CI](https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml/badge.svg)](https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml)
[![release](https://img.shields.io/github/v/release/JohnWangggg/memory-collider)](https://github.com/JohnWangggg/memory-collider/releases)
[![license](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

[中文 README](README.md) · [North Star](docs/NORTH_STAR.md) · [Drift Audit](docs/DRIFT_AUDIT.md) · [Roadmap](docs/ROADMAP.md) · [Reference](docs/reference.en.md) · [Changelog](CHANGELOG.md)

Break the local-optimum trap of personal AI memory: collide your knowledge graph and real working habits against high-bar external methodologies so cross-project principles and upstream guardrails land on your local skills **reviewably, verifiably, and rollback-ably**.

## Positioning

Memory Collider is not another static skill installer, realtime hook enforcer, or competing memory database. It sits between personal knowledge-graph memory (such as Nowledge Mem) and external high-bar engineering methodologies (see [`docs/NORTH_STAR.md`](docs/NORTH_STAR.md) and [`docs/ROADMAP.md`](docs/ROADMAP.md)):

- **v0.1–v0.5 (shipped foundation)**: a **local-first skill lifecycle and friction-guardrail engine** — subscribe to upstream skill packs, compile one canonical copy into multiple agent targets, and collide upstream changes, local edits, real session friction, and rule-audit verdicts into small, validated, rollback-able patches.
- **v0.6 (active direction)**: **graph-first cross-project synthesis, benchmark-driven cognitive collision, and Subgraph OKF exchange** — consume Nowledge Mem communities, crystals, and bridges to distill portable cross-project skills, run evidence-backed Workflow Retros on smooth-but-suboptimal habits, and export/diff anonymized Subgraph OKF ↔ Harness Adapter bundles.

| Neighboring tool | Question it answers | Memory Collider's boundary |
|---|---|---|
| `vercel-labs/skills` / skill installers | "How do I discover, install, and distribute skills?" | Memory Collider starts after installation: sync, maintenance, audit, repair, rollback |
| `backpass` | "How do session transcripts improve AGENTS.md / skills?" | The evidence philosophy overlaps; Memory Collider adds upstream baselines, multi-target compilation, write transactions, rule audits, patrols, and team distribution |
| `skilldrift` / drift scanners | "Did an upstream skill change?" | Memory Collider does not stop at drift alerts; it turns drift plus real friction into a gated patch |
| hook guardrails | "How do I block an action before it happens?" | Memory Collider does not replace realtime hooks; it maintains the long-lived rules and knowledge those hooks depend on |

## Capabilities

- **Four upstream kinds**: `git` (shallow clone + sparse checkout), `local_dir`, `raw_url` (ETag), `okf` knowledge packs; sync **blocks** on hidden Unicode, pipe-to-shell execution, secret exfiltration, and prompt injection.
- **Six trace sources**: local sessions from Nowledge Mem, Claude Code, opencode, Cursor, Devin CLI, and omp, deduplicated by Session UUID; opencode/devin/omp tool failures are structured facts, not inference from prose.
- **Structured patches**: the model may only emit whitelisted `patch_ops` primitives, never line-number diffs; the gatekeeper requires every citation to appear verbatim in the thread it quotes — hallucinated evidence is dropped.
- **Transactional writes**: canonical and all targets share one `history/<stamp>/manifest.json`, atomic writes plus two layers of optimistic locking; `collider rollback <stamp>` undoes the whole transaction at once.
- **Rule-audit loop**: `collider audit` judges every rule `compliant / violated / unobserved`; `violated` evidence feeds back into the collision pipeline to trigger rewrite proposals, and long-term `unobserved` rules become legitimate evidence for `rule_bloat_prune`.
- **Patrol automation**: `sync → collide → rotating audit` on a timer, disturbing you only for validated collisions or recurrences; a failed sync degrades to colliding against the last snapshot rather than missing the whole week.
- **Privacy fail-closed**: `privacy_spaces` locked local, first-run checks for new projects, L1/L2 redaction, and never a plaintext key in config.
- **Team collaboration**: `collider contribute` turns a reviewed collision into an upstream PR (evidence never leaves the machine), `collider team pull` lets an organization pin the upstream manifest.

## Installation

```bash
go install github.com/johnwangggg/memory-collider/cmd/collider@latest
```

Prebuilt binaries for each platform (macOS / Linux / Windows, amd64 / arm64) are also attached to [GitHub Releases](https://github.com/JohnWangggg/memory-collider/releases).

## 10-minute proof

No API key, no real sessions, no writes to host directories; the mock golden eval verifies the collision pipeline's five red lines:

```bash
go build -o bin/collider ./cmd/collider
./bin/collider eval
./bin/collider eval --bloat
```

## Quick start

```bash
collider init        # create ~/.memory-collider/ (0700); writes nothing to host directories
collider doctor      # validate config and gateways; any FAIL exits 2
```

Add an upstream subscription to `~/.memory-collider/config.yaml`:

```yaml
upstreams:
  - name: anthropic-skills
    type: git                 # git | local_dir | raw_url | okf
    url: git@github.com:org/skills.git
    ref: main
    paths: ["skills/"]
```

Then:

```bash
collider sync                      # fetch upstream snapshots, pinned in lockfile.json
collider collide --days 7          # read real sessions, produce a collision report
collider apply latest              # review TUI → write canonical/ and compile into targets
collider apply latest --gui        # the same review discipline in a native desktop window
collider status                    # upstream pins, target sync state, skill health
collider rollback <stamp>          # undo the whole transaction if unhappy
```

The exact semantics of every command, all flags, and exit-code contracts are in the [reference](docs/reference.en.md).

## Commands at a glance

| Command | What it does |
|---|---|
| `init` / `doctor` | Initialize the state directory; diagnose config, gateways, and local sources |
| `sync` | Sync upstream snapshots and baselines; block when the security scan fails |
| `collide` | The four-way collision: trace screening → friction clusters → collision → gatekeeper validation |
| `apply` / `adopt` | Review and land patches; adopt existing skills into management |
| `audit` | Judge whether existing rules actually fire (read-only on skills, append-only ledger) |
| `outcome` | Recurrence tracking for applied guardrails |
| `eval` | Re-verify pipeline red lines on the 50-case Golden set (`--live` against a real gateway) |
| `ignore` | Make review decisions stick: skip cooldown / permanent ignore / remind on upstream change |
| `history` / `rollback` | Inspect apply history; roll back by stamp or by skill |
| `patrol` / `schedule` | Unattended patrol; hook onto launchd / cron / Task Scheduler |
| `ui` | Native desktop window: read-only evidence overview, patrol cost/value signal panel, trial funnel, rule drill-down and verdict timelines; appearance writes only `state/ui_prefs.json` |
| `mcp` | stdio MCP server: read-only patrol / trial / verdict / signal summary tools by default; promote and rollback require a human typing yes in the terminal |
| `export` | Export as a rulesync source tree for long-tail formats |
| `mem` | Nowledge Mem MCP channel (probe / push) |
| `trigger` | Thin trigger SKILL.md: end-of-session deterministic collision |
| `contribute` / `team` | Turn collisions into upstream PRs; organization-pinned upstream manifest |
| `projects` | First-run privacy checks for new projects (local / remote) |

## The four-target compilation contract

| Target | Written to | Rules |
|---|---|---|
| `claude_code` / `agents_standard` | `<path>/<name>/SKILL.md` + `references/` | Validates kebab-case ≤64, `description` ≤1024; external symlinks skipped by default — never write into someone else's package cache |
| `agents_md` / `CLAUDE.md` | `<path>` | Edits only inside `<!-- memory-collider:begin id="..." hash="..." -->` fences; default `guardrails_summary` ≤300 tokens, truncated per line with a note that the full text lives in `canonical/` |
| `cursor` | `<path>/<name>.mdc` | Forces `description` / `globs` / `alwaysApply: false` / `managed_by: memory-collider`; files without the marker are never touched |
| `nowledge_mem_mcp` | `http://127.0.0.1:14242/mcp` | Bound `skill_id` → `propose_skill_improvement` + `suggest_skill_check`; new skill → `create_skill`. Everything goes through Mem review |

Handwritten content outside the fences is always preserved byte for byte; recompiling the same fence is idempotent (identical content is a `skip`).

## Design principles

The full invariant list lives in the [reference](docs/reference.en.md#key-invariants); these few best show the project's character:

- Never a plaintext key in config: a remote gateway's `api_key` must be `${ENV_VAR}`, expanded in memory only.
- `<!-- memory-collider:preserve -->` and `## Local Overrides` are sacred ground: patches hitting a preserve zone are refused outright; zones only grow, never change.
- Budgets are hard gates: `max_tokens_per_run` / `max_remote_cost_usd` are accounted before any request is sent. A remote gateway with the dollar cap enabled must carry `pricing_per_1m`; without pricing the call fails closed. `max_remote_cost_usd: 0` is the explicit token-only mode.
- Re-proposing an identical rule is refused; repeat runs do not bloat skills.
- Runtime logs carry no conversation text or request bodies; the single exception is explicit `--debug-unsafe`, which prints a warning first.
- `--json` is a contract, not a switch: stdout carries exactly one JSON document, and empty results are `[]`, not a sentence.
- An unreadable file is a refusal, not an overwrite; `EACCES` must never be treated as "file does not exist".
- `--dry-run` previews the same plan: it walks the same path and simply never writes; an unpriced remote dollar estimate is shown as `unknown`, not disguised as `$0`.

## Repository layout

| Directory | Contents |
|---|---|
| `AGENTS.md` | Execution guardrails, hard stop rules, and verification gates for coding agents |
| `cmd/`, `internal/` | The entire Go CLI |
| `phase0/` | Python minimal evaluation pipeline and the 50-case Golden set (the Go pipeline must match it case by case — pinned by tests) |
| `docs/NORTH_STAR.md` / `DRIFT_AUDIT.md` / `ROADMAP.md` | North Star specification, v0.5 drift audit, and active v0.6 roadmap |
| `docs/experiments/` | Real external-pack and workflow experiment notes |
| `docs/reference.en.md` / `docs/reference.zh.md` | The complete reference of commands, the compilation contract, and the invariants |
| `internal/collide/prompts/` | Stage 1/2 prompts (byte-identical to `phase0/prompts/`) |

## Verification

```bash
go test ./...                                         # full Go suite
python3 -m unittest discover -s phase0 -p "test_*.py" # Phase 0 Python
python3 phase0/eval_runner.py --mode mock             # 50-case Golden (Python side, offline)
collider eval                                         # Go pipeline on the same 50 cases (mock, 0.01s)
collider patrol --no-sync --dry-run                   # one dry patrol run (no requests, no notification)
bash scripts/e2e_gui_apply.sh                          # native apply GUI end to end (local desktop session)
```

CI runs the full test suite on macOS / Ubuntu / Windows (including race, govulncheck, JSON contract) and cross-compiles for four platforms. Windows is no longer only a cross-compile target: path, permission and line-ending differences have regression coverage.

## Contributing and security

- Contribution workflow in [CONTRIBUTING.md](CONTRIBUTING.md); security policy in [SECURITY.md](SECURITY.md).
- Optional integration with [magpie](https://usemagpie.ai)'s library distribution is documented in the [reference](docs/reference.en.md#working-alongside-magpie-library-optional).

## License

MIT; see `LICENSE`.
