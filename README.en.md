# Memory Collider

[![CI](https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml/badge.svg)](https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml)
[![release](https://img.shields.io/github/v/release/JohnWangggg/memory-collider)](https://github.com/JohnWangggg/memory-collider/releases)
[![license](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

[中文](README.md) · [North Star](docs/NORTH_STAR.md) · [Roadmap](docs/ROADMAP.md) · [Reference](docs/reference.en.md) · [Changelog](CHANGELOG.md)

> **Not a second memory system. From your authorized real work materials, find the one step most worth changing on your next recurring task, try it once, and let actual rework reduction decide whether to keep it.**

---

## Why Memory Collider?

Personal AI memory and native host rules (Nowledge Mem's background skill/rule drafts, Claude Code auto-memory, Cursor Rules, Codex `AGENTS.md`) are already getting good at recording history and preferences. Yet everyday productivity rarely stalls because "the AI forgot" — it stalls on three gaps:

1. **The Local Optimum Trap**
   Summarizing your own history reinforces smooth, zero-error habits that quietly waste rework time. Without an independent external bar, self-distillation rarely challenges *which concrete step* to change next time.
2. **Memory & Rule Management Is Too Heavy**
   Requiring a dedicated memory database, dozens of skill files, and routine CLI maintenance loses most users within days. What works in practice is **zero-Mem cold start**, **at most one evidence-backed step per task**, and trying it once before persisting anything.
3. **Safe Cross-Host Persistence & Rollback**
   Once a change actually reduces rework, carrying it across Claude Code, Cursor, Codex, OpenCode, and OMP — with fail-closed privacy gates, L1/L2 redaction, and atomic rollback — requires an auditable local loop.

Memory Collider focuses on a tight loop: **zero-Mem-first, evidence-gated retro (`collider retro`) → try one step once → compile transactionally with one-command rollback only after it proves value**. Nowledge Mem graph enrichment remains an **optional advanced source**, never a cold-start prerequisite (see [North Star](docs/NORTH_STAR.md) and [Roadmap](docs/ROADMAP.md) for the `v0.7` plan).

---

## How It Works

```mermaid
flowchart LR
    subgraph Local["Your Real Context (Local)"]
        G["Nowledge Mem Graph\nCommunities · Crystals · Bridges"]
        S["6-Source Session Traces\nIncluding Smooth Zero-Error Sessions"]
    end

    subgraph External["External Benchmark Pool (role: benchmark)"]
        B["Methodology Packs / Peer Subgraph OKF\nRead-Only Reference · Static Security Scan · Never Bulk-Compiled"]
    end

    subgraph Engine["Memory Collider"]
        R["collider retro\nCognitive Diff & 4-Bucket Triage"]
        Y["collider synthesize\nCross-Project Graph Distillation (>=2 Projects)"]
        C["collider collide / audit\nFriction + Upstream 3-Way Collision"]
        X["collider subgraph\nSanitized OKF Export & Peer Diff"]
    end

    subgraph Targets["Transactional Multi-Target Compile (One-Command Rollback)"]
        K["canonical/ Single Source of Truth"]
        T["Claude Code · Agents Standard\nAGENTS.md · Cursor · Nowledge Mem"]
    end

    G & S --> R
    B --> R
    G --> Y
    S & B --> C
    G & B --> X
    R & Y & C --> K --> T
```

---

## Core Capabilities

### 1. Benchmark-Driven Cognitive Collision & Triage (`collider retro`)
Compare how you *actually* work across recent sessions (**explicitly including smooth, zero-error sessions**) and graph communities against external high-bar methodology packs (such as `superpowers`, `trailofbits/skills`, or `mattpocock/skills`):
- **Never bulk-compile external packs**: subscribe packs with `role: benchmark` (read-only reference pool), run 4-bucket triage (`already_internalized` / `high_value_gap_pilot` / `heavy_needs_adaptation` / `not_applicable`), and promote only the highest-lift items through `pilot → active`.
- **Anti-Fluff Gate**: every finding must cite ≥2 local graph/session anchors plus a verbatim external benchmark quote. When no real gap exists, emit a quiet report instead of filler.
- **Structural Escalation**: when prose rules keep failing repeatedly, recommend escalating them into a `lint`, `test`, or validation script instead of piling on more markdown.

### 2. Graph-First Cross-Project Synthesis (`collider synthesize`)
Consume Nowledge Mem's high-order structures (`communities`, `crystals`, `bridge nodes`) instead of flat single-memory scraping:
- Promote only isomorphic engineering principles proven across **≥2 independent projects/communities** into portable global skills.
- Enforce the **Portability & Scope Separation Gate**: block single-project paths, bundle IDs, hex colors, and repo-local APIs from leaking into global skills, automatically routing project-specific rules to `project:<id>`.

### 3. Subgraph OKF Exchange (`collider subgraph`)
- `collider subgraph export`: slice your graph by community, label, or entity into a self-contained, anonymized OKF bundle (gated by L1/L2 redaction and public-hygiene checks), with `--adapters` to emit `.claude/skills`, `.cursor/rules`, and `AGENTS.md`.
- `collider subgraph diff`: statically scan an external peer OKF bundle first, then diff it against your local communities and canonical skills to surface missing high-value workflows, covered practices, and environment conflicts.

### 4. Friction Guardrails, Rule Auditing & Transactional Compilation (`collide` / `audit` / `apply` / `rollback`)
- **Six trace sources**: Nowledge Mem, Claude Code, opencode, Cursor, Devin CLI, and omp, deduplicated by Session UUID (structured tool failures for opencode/devin/omp).
- **Closed-loop rule auditing**: `collider audit` grades rules as `compliant / violated / unobserved`, respecting `disable-model-invocation: true` manual skills so they are never misclassified or auto-pruned.
- **Transactional multi-target compilation**: see [the four-target compilation contract](docs/reference.en.md#the-four-target-compilation-contract); `canonical/` and all targets share one `history/<stamp>/manifest.json` so `collider rollback <stamp>` reverts everything atomically.

---

## Architectural Boundaries

| Layer | Owner | Owns | Does Not Own |
|---|---|---|---|
| **Memory & Knowledge Graph** | Nowledge Mem (or equivalent local store) | Session ingestion, entity/relation graph, community clustering, crystals | External benchmark collision, multi-harness compilation & rollback |
| **Memory Value Activation & Collision** | **Memory Collider** | Cross-project graph synthesis, benchmark `retro` cognitive diff, Subgraph OKF exchange, upstream 3-way evolution, transactional compilation | Raw memory storage, realtime tool-call blocking |
| **Execution Runtime** | Claude Code / Cursor / Codex / OpenCode / OMP / Alma | Session execution, context loading, runtime hooks | Cross-harness canonical lifecycle & external methodology triage |

---

## Quick Start

### Install

```bash
# macOS (Homebrew)
brew install --cask johnwangggg/tap/memory-collider

# Or build from source (Go 1.24+, pure Go, CGO_ENABLED=0)
go build -o bin/collider ./cmd/collider
```

### Run Your First Cognitive Collision in 5 Minutes

```bash
# 1. Initialize ~/.memory-collider (0700) and verify your environment
collider init
collider doctor

# 2. Subscribe an external methodology pack as a read-only benchmark pool
#    in ~/.memory-collider/config.yaml:
# upstreams:
#   - name: superpowers
#     type: git
#     role: benchmark
#     url: https://github.com/obra/superpowers.git
#     ref: main
#     paths: ["skills/"]

# 3. Sync and run static security scanning before any model sees external text
collider sync

# 4. Run a Workflow Retro & 4-bucket onboarding triage against your real sessions
collider retro --upstream superpowers --space default --days 7 --out retro.md

# 5. Distill cross-project principles from your Nowledge Mem graph
collider synthesize --space default --min-projects 2 --out synthesis.md

# 6. Apply reviewed changes atomically; roll back in one command anytime
collider apply latest
collider rollback <stamp>
```

Full command surface, config schema, and target specs live in the [Go CLI reference](docs/reference.en.md#go-cli-reference).

### What Does the Output Look Like?

Instead of generic LLM advice, `collider retro` triages every skill in an external pack and only surfaces evidence-backed gaps (see full sanitized examples in [docs/examples/sample-outputs.md](docs/examples/sample-outputs.md)):

```markdown
# Upstream Pack Onboarding Triage (`superpowers`)
- Sessions analyzed: 13 (13 smooth / zero-error)
- External benchmarks: 15 scanned, 15 clean
- Redaction: 1 sensitive span(s) masked before LLM call

- `test-driven-development` -> `high_value_gap_pilot`: Current order is "edit code -> hit red regression -> patch assertions"; low-cost pilot with verifiable failure evidence.
- `systematic-debugging`    -> `already_internalized`: Failures are already diagnosed layer-by-layer with post-fix verification.
- `executing-plans`         -> `heavy_needs_adaptation`: Assumes external ledger scripts that conflict with existing repo conventions.
- `diagnosing-superpowers`  -> `not_applicable`: Only targets upstream bug reports for the benchmark pack itself.
```

---

## Safety by Construction

Memory Collider is **local-first and fail-closed** by default. See [Key invariants](docs/reference.en.md#key-invariants) for the full contract:

- **Fail-closed privacy gates**: `privacy_spaces` and unknown projects are denied by default; L1/L2 secret and high-entropy redaction runs before any remote LLM call.
- **Upstream static security scan**: every external repo or OKF pack is scanned for hidden Unicode, pipe-to-shell commands, secret exfiltration, prompt injection, and unreviewed privilege escalation before a model reads it.
- **Anti-hallucination & anti-bloat**: machine patches use whitelisted `patch_ops` only, citations must appear verbatim in the quoted thread, and `<!-- memory-collider:preserve -->` / `## Local Overrides` regions are strictly protected.
- **Atomic transactions & hard budgets**: two-layer optimistic locking + unified `manifest.json` rollback; `max_tokens_per_run` and USD caps are enforced before requests leave the machine.
- **Strict CLI contracts**: `--json` emits exactly one JSON document on stdout; blocked/refused states consistently exit with code `2`.

---

## Docs & Verification

| Document | Purpose |
|---|---|
| [docs/NORTH_STAR.md](docs/NORTH_STAR.md) | Vision, three-layer value model, and architectural boundaries |
| [docs/ROADMAP.md](docs/ROADMAP.md) | Milestone status and active work queue |
| [docs/examples/sample-outputs.md](docs/examples/sample-outputs.md) | Sanitized real output excerpts from `retro` and `synthesize` |
| [docs/reference.en.md](docs/reference.en.md) / [reference.zh.md](docs/reference.zh.md) | Full CLI reference, compilation contract, and key invariants |
| [AGENTS.md](AGENTS.md) | Coding-agent guardrails and verification gates |
| [CONTRIBUTING.md](CONTRIBUTING.md) · [SECURITY.md](SECURITY.md) | Contribution workflow and security reporting |

Run the full verification suite locally:

```bash
make check                      # gofmt, go vet, go test, phase0 unittest, -race, collider eval
make cross                      # linux/darwin/windows cross-compile
./scripts/check_public_hygiene.sh
```

## License

[MIT](LICENSE)
