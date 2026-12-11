<div align="center">

<img src="docs/assets/logo.svg" alt="Memory Collider" width="112" height="112" />

<h1>Memory Collider</h1>

<p><strong>Not a second memory system.</strong><br/>
Find the single highest-leverage step to change on your next recurring task — backed by verbatim evidence, tried once with zero persistent writes, and kept only when it measurably cuts rework.</p>

<p>
  <a href="https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml"><img src="https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://github.com/JohnWangggg/memory-collider/releases"><img src="https://img.shields.io/github/v/release/JohnWangggg/memory-collider" alt="Release" /></a>
  <img src="https://img.shields.io/badge/go-1.24%2B-00ADD8?logo=go&logoColor=white" alt="Go 1.24+" />
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="MIT License" /></a>
  <a href="CONTRIBUTING.md"><img src="https://img.shields.io/badge/PRs-welcome-brightgreen.svg" alt="PRs Welcome" /></a>
</p>

<p>
  <a href="README.zh.md">中文文档</a> ·
  <a href="#quick-start">Quick Start</a> ·
  <a href="docs/NORTH_STAR.md">North Star</a> ·
  <a href="docs/ROADMAP.md">Roadmap</a> ·
  <a href="docs/reference.en.md">CLI Reference</a> ·
  <a href="CHANGELOG.md">Changelog</a>
</p>

</div>

---

## Why Memory Collider?

Personal AI memory and native host rules (Nowledge Mem's background skill/rule drafts, Claude Code auto-memory, Cursor Rules, Codex `AGENTS.md`) are already good at recording history and preferences. Everyday productivity rarely stalls because *"the AI forgot"* — it stalls on three gaps:

| Dimension | Native Host Auto-Memory | Plain AI Retro | **Memory Collider** |
|---|---|---|---|
| **Breaks the Local Optimum Trap** | Reinforces smooth, zero-error habits | Generic advice, easy to hallucinate | Collides real rework spans against a pinned external rubric (`rework-v1`) |
| **Evidence Integrity** | Summarized prose | Unchecked quotes & self-confirmation | **Single-field verbatim quote gate** + independent-event deduplication |
| **Cold-Start Friction** | Tied to one host | Copy-paste, no privacy guardrail | **Zero-Mem, zero-config default** (`--input`, `--stdin`, `--current-project --source opencode`) |
| **Write Discipline** | Silently appends rules | Manual copy-paste | **Try Once (0 persistent writes)**; transactional `apply` + `rollback` only after proof |
| **Privacy & Safety** | Host-dependent | Manual redaction | **Fail-closed privacy gates**, L1/L2 redaction, loopback-only single-step generation |

Memory Collider enforces a tight, falsifiable loop: **zero-Mem-first, evidence-gated single-step retro (`collider retro`) → try one step once (0 persistent writes) → compile transactionally with one-command rollback only after rework actually drops**. Nowledge Mem graph enrichment remains an **optional advanced layer**, never a cold-start prerequisite (see [North Star](docs/NORTH_STAR.md) and [Roadmap](docs/ROADMAP.md)).

---

## How It Works

```mermaid
flowchart LR
    subgraph Input["Authorized Local Evidence (Explicit, Least-Privilege)"]
        I["--input <file> · --stdin\n(exported chat, revisions, review notes)"]
        O["--current-project --source opencode\n(exact cwd match, read-only SQLite, 0 WAL sidecars)"]
    end

    subgraph Core["Memory Collider Core (Zero-Mem Default)"]
        R["collider retro (single-step default)\nMiddle-Rework Extraction · L1/L2 Redaction\nVerbatim Quote & Independent-Event Gate · rework-v1"]
        Card["At Most 1 Single-Step Card\n(What to change / Why + Verbatim Quote / How to verify)\nor Honest Silence (insufficient_evidence / blocked_by_privacy / no_worthwhile_change)"]
    end

    subgraph Optional["Optional Advanced Layer (--full / Multi-Host)"]
        G["Nowledge Mem Graph & Benchmark Packs (role: benchmark)\ncollider retro --full · collider synthesize · collider apply / rollback"]
    end

    I & O --> R --> Card
    Card -. "Only after measured rework drops" .-> Optional
```

---

## Quick Start

### Install

```bash
# macOS (Homebrew cask, installs the `collider` binary)
brew install --cask johnwangggg/tap/memory-collider

# Or build from source (Go 1.27.5+, pure Go, zero CGO)
CGO_ENABLED=0 go build -o bin/collider ./cmd/collider

# Verify installation
collider --version   # or ./bin/collider --version
```

Prebuilt `linux` / `darwin` / `windows` (`amd64` and `arm64`) archives with `checksums.txt` are also available on [GitHub Releases](https://github.com/JohnWangggg/memory-collider/releases).

### Zero-Mem Single-Step Retro in 60 Seconds

No `config.yaml`, no Nowledge Mem, no network calls, and **0 persistent writes**:

```bash
# 1. Preview scope and L1/L2 redaction on a local rework note or exported chat
collider retro --input ./notes/pr-rework.txt

# 2. Or pipe directly from stdin (plain UTF-8 or retro-input/v1 JSON)
cat ./notes/pr-rework.txt | collider retro --stdin --json

# 3. Or inspect recent OpenCode sessions for the exact current directory (read-only, 0 WAL sidecars)
collider retro --current-project --source opencode --json

# 4. Generate at most 1 verbatim-verified single-step card via an explicit local loopback gateway
collider retro --input ./notes/pr-rework.txt --gateway local-ollama
```

> Bare `collider retro` never scans disks, reads stdin, or touches the network — it returns an explicit `insufficient_evidence` preview immediately.

<details>
<summary><strong>Optional Advanced Mode (<code>--full</code>, Nowledge Mem Graph, and Multi-Host Compilation)</strong></summary>

```bash
# Initialize ~/.memory-collider (0700) and verify environment
collider init
collider doctor

# Sync subscribed role:benchmark packs with mandatory static security scanning
collider sync

# Run full v0.6 multi-section Cognitive Diff & 4-bucket upstream pack triage
collider retro --full --upstream superpowers --space default --days 7 --out retro.md

# Distill cross-project principles from Nowledge Mem (>=2 independent projects)
collider synthesize --space default --min-projects 2 --out synthesis.md

# Apply reviewed changes transactionally; roll back in one command anytime
collider apply latest
collider rollback <stamp>
```

</details>

Full command surface, config schema, and target specs live in the [Go CLI reference](docs/reference.en.md#go-cli-reference).

### What Does the Output Look Like?

In default single-step mode, without a configured gateway `collider retro` previews the exact input scope without calling a model or generating suggestions (`0` persistent writes). With a local gateway, it returns either **one concrete step backed by verbatim quotes** or an honest silence state (`insufficient_evidence` / `blocked_by_privacy` / `no_worthwhile_change`). Sanitized `--full` triage and `synthesize` examples live in [docs/examples/sample-outputs.md](docs/examples/sample-outputs.md).

```markdown
# Single-Step Retro

- Rubric: `rework-v1`
## Step To Try Once

Confirm required fields, owner, and deadline before drafting section 2.

- **Why:** Section 2 had to be redone because owner and deadline were not confirmed before drafting.
- **How to verify:** Zero post-draft revisions for missing owner or deadline fields.
- **Rubric anchor (`rework-v1`):** "Confirm scope, acceptance criteria, and key fields before drafting or coding."
- **Scope note:** backed by a single evidence source — suitable for a one-time trial, not a cross-session habit.
- **Verbatim evidence:**
  - `thread:input-session-1` — "Wait, we forgot owner and deadline, please redo section 2."
```

---

## Core Capabilities

### 1. Zero-Mem Single-Step Retro (`collider retro`, default)
- **Explicit, least-privilege inputs**: `--input <file>`, `--stdin` (UTF-8 text or `retro-input/v1` JSON), or `--current-project --source opencode`.
- **Middle-of-thread rework extraction**: captures revision, rollback, and error turns in the middle of sessions instead of only head/tail summaries.
- **Verbatim single-field gate & independent-event dedupe**: every quote must match a single field verbatim (no cross-field splicing), and duplicated imports or thread + derived Crystal pairs never double-count.
- **One card or honest silence**: emits at most one actionable step (`what to change / why / how to verify`), or explicit silence.

### 2. Full Cognitive Diff & 4-Bucket Pack Triage (`collider retro --full`)
- **Never bulk-compile external packs**: subscribe packs as `role: benchmark` (read-only reference pool), triage skills into `already_internalized` / `high_value_gap_pilot` / `heavy_needs_adaptation` / `not_applicable`, and promote only proven items through `pilot → active`.
- **Structural escalation**: recommends turning repeatedly violated prose rules into `lint`, `test`, or validation scripts instead of piling on more markdown.

### 3. Optional Graph Synthesis, Subgraph OKF & Transactional Multi-Host Compile
- **Cross-project synthesis (`collider synthesize`)**: consumes Nowledge Mem `communities`, `crystals`, and `bridges`, promoting only principles proven across ≥2 independent projects while keeping repo-local details isolated.
- **Subgraph OKF exchange (`collider subgraph`)**: export sanitized OKF knowledge bundles and statically scan + diff peer packs before adopting anything.
- **Transactional multi-target compilation (`apply` / `rollback`)**: see [the four-target compilation contract](docs/reference.en.md#the-four-target-compilation-contract); `canonical/` and all targets (`.claude/skills`, `.agents/skills`, `.cursor/rules`, `AGENTS.md`) share one `history/<stamp>/manifest.json` for atomic rollback, preserving `disable-model-invocation: true` manual-trigger semantics.

---

## Architectural Boundaries

| Layer | Owner | Owns | Does Not Own |
|---|---|---|---|
| **Memory & Knowledge Graph** | Nowledge Mem (optional) | Session ingestion, entity/relation graph, community clustering, crystals | External benchmark collision, multi-harness compilation & rollback |
| **Evidence-Gated Retro & Compilation** | **Memory Collider** | Zero-Mem single-step retro, verbatim evidence gates, optional graph synthesis & 4-bucket triage, transactional multi-host compilation | Raw memory storage, realtime tool-call blocking |
| **Execution Runtime** | Claude Code / Cursor / Codex / OpenCode / OMP / Alma | Session execution, context loading, runtime hooks | Cross-harness canonical lifecycle & external methodology triage |

---

## Safety by Construction

Memory Collider is **local-first and fail-closed** by default. See [Key invariants](docs/reference.en.md#key-invariants) for the complete contract:

- **Fail-closed privacy gates**: single-step mode rejects remote/non-loopback gateways outright (`blocked_by_privacy`, exit `2`, 0 requests) and hardens loopback clients against proxies, redirects, and DNS rebinding. Full mode denies `privacy_spaces` and unknown projects by default; L1/L2 secret and high-entropy redaction runs before any LLM call.
- **Least-privilege read-only access**: `--current-project --source opencode` matches canonical directories verbatim (no subdirectories, sibling prefixes, or whitespace trimming) and refuses active WAL databases rather than creating `-wal`/`-shm` sidecars.
- **Upstream static security scan**: every external repo or OKF pack is scanned for hidden Unicode, pipe-to-shell commands, secret exfiltration, prompt injection, and unreviewed privilege escalation before any model reads it.
- **Anti-hallucination & anti-bloat**: machine patches use whitelisted `patch_ops` only; `<!-- memory-collider:preserve -->` and `## Local Overrides` regions are strictly protected.
- **Atomic transactions & hard budgets**: two-layer optimistic locking + unified `manifest.json` rollback; `max_tokens_per_run` and USD caps are checked before requests leave the machine.
- **Strict CLI contracts**: `--json` emits exactly one JSON document on stdout; blocked/refused states consistently exit with code `2`.

---

## Documentation & Verification

| Document | Purpose |
|---|---|
| [docs/NORTH_STAR.md](docs/NORTH_STAR.md) | `v0.7` vision, rework-reduction-first principle, and architectural boundaries |
| [docs/ROADMAP.md](docs/ROADMAP.md) | `v0.7` P0/P1/P2 gates, frozen tracks, and active work queue |
| [docs/examples/sample-outputs.md](docs/examples/sample-outputs.md) | Sanitized real output excerpts from `retro` and `synthesize` |
| [docs/reference.en.md](docs/reference.en.md) · [docs/reference.zh.md](docs/reference.zh.md) | Full CLI reference, four-target compilation contract, and key invariants |
| [AGENTS.md](AGENTS.md) | Coding-agent guardrails and verification gates |
| [CONTRIBUTING.md](CONTRIBUTING.md) · [SECURITY.md](SECURITY.md) | Contribution workflow and security reporting |

Run the full verification suite locally:

```bash
make check                      # gofmt, go vet, go test, phase0 unittest, -race, collider eval
make cross                      # linux/darwin/windows cross-compile
./scripts/check_public_hygiene.sh
```

## License

Released under the [MIT License](LICENSE).
