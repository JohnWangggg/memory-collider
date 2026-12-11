<div align="center">

<img src="docs/assets/logo.svg" alt="Memory Collider" width="112" height="112" />

<h1>Memory Collider</h1>

<p><strong>Break the personal memory local-optimum trap.</strong><br/>
Not a second memory store, not a bulk-install skill marketplace, and not an inward-only AI retro prompt — an <strong>evidence-based external methodology collider</strong> that collides security-scanned expert skill packs against your local rules and real work traces, with fail-closed privacy and one-command rollback.</p>

<p>
  <a href="https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml"><img src="https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://github.com/JohnWangggg/memory-collider/releases"><img src="https://img.shields.io/github/v/release/JohnWangggg/memory-collider" alt="Release" /></a>
  <img src="https://img.shields.io/badge/go-1.27.5%2B-00ADD8?logo=go&logoColor=white" alt="Go 1.27.5+" />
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

Inward-only memory and self-retro tools (**Nowledge Mem** background skill/rule drafts, **`deja-vu`** local session search, **Claude Code** auto-memory, **Cursor Rules**, or pasting a session into a plain AI prompt) only look **inward** at your own past. They are great at recording history, yet they inevitably reinforce your existing blind spots. Meanwhile, blindly installing 50 community `SKILL.md` files bloats agent context and clashes with your local toolchain.

| Dimension | Inward-Only Memory & Self-Retro | Bulk-Installing Skill Packs | **Memory Collider** |
|---|---|---|---|
| **Breaks the Local Optimum Trap** | Reinforces smooth, zero-error habits | Dumps unverified prose without checking fit | Collides **external expert methodology packs** against your **real work traces & local rules** |
| **Context Discipline** | Summarizes past notes | Bloats prompt with redundant or irrelevant skills | **4-Bucket Progressive Pack Triage**: filters out `already_internalized` & `not_applicable`, pilots only proven gaps |
| **Upstream Evolution** | No upstream awareness | Next sync overwrites your local constraints | **Upstream × Local Override × Real Traces** three-way evolution preserving `## Local Overrides` |
| **Evidence & Safety** | Unchecked prose or host-dependent | Untrusted third-party instructions | **Mandatory static security scan** before any LLM call, verbatim evidence gates, L1/L2 redaction, fail-closed privacy |
| **Write & Rollback** | Silent appends or manual edits | Irreversible file sprawl | **Reviewed transactional `apply`** across hosts + single-stamp atomic `rollback` |

Memory Collider closes a disciplined outward × inward loop: **subscribe external packs as read-only benchmarks (`sync` + static scan) → 4-bucket progressive triage & cognitive diff (`retro --upstream`) → selectively pilot & evolve via three-way merge (`adopt` / `collide` / `apply`) with one-command `rollback`**. See [North Star](docs/NORTH_STAR.md) and [Roadmap](docs/ROADMAP.md) for the full product thesis and empirical lessons.

---

## How It Works

```mermaid
flowchart LR
    subgraph Outward["External Methodologies (Read-Only Benchmarks)"]
        U["Curated Skill Packs & Peer OKF Bundles\n(superpowers, trailofbits, golang-skills, OKF)\nStatic Security Scan before any model reads"]
    end

    subgraph Inward["Your Real Context (Fail-Closed & L1/L2 Redacted)"]
        T["Cross-Tool Local Traces\n(Claude Code · OpenCode · Cursor · Devin · OMP)"]
        G["Nowledge Mem Graph (Optional Enrichment)\n(communities · crystals · bridges)"]
        L["Canonical Skills & Local Overrides"]
    end

    subgraph Core["Memory Collider Engine"]
        Triage["4-Bucket Pack Triage & Cognitive Diff\n(collider retro --upstream <pack>)\nalready_internalized · high_value_gap_pilot\nheavy_needs_adaptation · not_applicable"]
        Evolve["Three-Way Evolution & Transactional Compile\n(collider adopt / collide / apply / rollback)\nUpstream × Local Override × Real Traces\n+ Subgraph OKF Harness Adapters"]
    end

    U & T & G --> Triage
    Triage -. "Human-reviewed pilot only" .-> Evolve
    L --> Evolve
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

### External Methodology Collision in 3 Steps

```bash
# 1. Initialize ~/.memory-collider (0700) and verify environment & gateways
collider init
collider doctor

# 2. Subscribe external packs in config.yaml with role: benchmark, then sync + security-scan
collider sync

# 3. Run 4-bucket progressive pack triage & cognitive diff against your real traces (+ optional Nowledge Mem graph)
collider retro --upstream superpowers --space default --days 7 --out retro-superpowers.md

# 4. Selectively adopt a high_value_gap_pilot skill and evolve with transactional multi-host rollback
collider adopt ~/.memory-collider/cache/bases/superpowers/test-driven-development
collider collide --days 7 --space default
collider apply latest
collider rollback <stamp>
```

<details>
<summary><strong>Cross-Project Graph Synthesis, Subgraph OKF & Zero-Config Local Preview</strong></summary>

```bash
# Distill cross-project principles from Nowledge Mem (>=2 independent projects)
collider synthesize --space default --min-projects 2 --out synthesis.md

# Export an anonymized domain Subgraph OKF bundle (+ multi-harness adapters) and diff peer bundles
collider subgraph export --space default --community storage --out ./bundle --adapters
collider subgraph diff ./peer-bundle --space default --out diff.md

# Lightweight zero-config local preview helper (no config.yaml, 0 persistent writes)
collider retro --input ./notes/session-export.txt --json
collider retro --current-project --source opencode --json
```

</details>

Full command surface, config schema, and target specs live in the [Go CLI reference](docs/reference.en.md#go-cli-reference).

### What Does the Output Look Like?

Instead of blindly dumping dozens of external skills into your agent, `collider retro --upstream <pack>` classifies every skill into four actionable buckets backed by verbatim local evidence, and highlights concrete workflow gaps and structural escalation candidates. Full sanitized examples (including `synthesize`) live in [docs/examples/sample-outputs.md](docs/examples/sample-outputs.md).

```markdown
# Upstream Pack Onboarding Triage (`superpowers`)

- Sessions analyzed: 13 (13 smooth / zero-error)
- External benchmarks: 15 scanned, 15 clean
- Redaction: 1 sensitive span(s) masked before LLM call

## Upstream Pack Onboarding Triage

- `brainstorming` -> `high_value_gap_pilot`: Design comparison and implementation are compressed into one turn with no reviewable design doc; low-cost pilot candidate.
- `test-driven-development` -> `high_value_gap_pilot`: Coverage grows, but the order is "edit code -> patch failing tests"; piloting red-green-refactor yields pre-change failure proof.
- `systematic-debugging` -> `already_internalized`: Failures are already diagnosed layer-by-layer with post-fix verification rather than guesswork.
- `executing-plans` -> `heavy_needs_adaptation`: Assumes custom workspace ledger scripts that duplicate existing repo conventions.
- `diagnosing-superpowers` -> `not_applicable`: Targets upstream bug-report transcripts specific to the benchmark pack itself.

## Structural Escalation Candidates

- `project:repo-cli` -> escalate to `lint`: Add a repo-level CI lint check instead of repeating prose reminders.

## Optional Follow-Up Actions

- **pilot_benchmark** `test-driven-development` (`collider adopt superpowers/test-driven-development`)
```

---

## Core Capabilities

### 1. External Pack Subscription, Security Scan & 4-Bucket Triage (`sync` + `retro --upstream`)
- **Never bulk-compile external packs**: subscribe community repos (`git`, `local_dir`, `raw_url`, `okf`) as `role: benchmark` (read-only reference pool).
- **Mandatory static security scanning**: every external skill passes `internal/upstream/scan.go` (blocking hidden Unicode, pipe-to-shell commands, secret exfiltration, prompt injection, and unreviewed privilege escalation) before any model reads it, while tolerating benign nested YAML metadata found in real community `SKILL.md` packs.
- **4-bucket progressive funnel**: classifies every external skill against your actual sessions (including smooth, zero-error sessions) into `already_internalized`, `high_value_gap_pilot`, `heavy_needs_adaptation`, or `not_applicable` — backed by verbatim local evidence and an Anti-Fluff gate.
- **Structural escalation**: when prose reminders keep failing, recommends escalating structurally (**Architecture → Types → Lint → Test → Prose Rule**) instead of piling on more Markdown.

### 2. Upstream-Aware Three-Way Evolution & Transactional Multi-Host Compile (`collide` / `adopt` / `apply` / `rollback`)
- **Three-way collision (`Upstream × Local Override × Real Traces`)**: consumes 6 trace sources (Nowledge Mem, Claude Code, OpenCode, Cursor, Devin CLI, OMP) with UUID deduplication and structured tool-error signals; merges upstream updates without overwriting your `<!-- memory-collider:preserve -->` or `## Local Overrides` zones.
- **Transactional four-target compilation**: see [the four-target compilation contract](docs/reference.en.md#the-four-target-compilation-contract); `canonical/` and all targets (`.claude/skills`, `.agents/skills`, `.cursor/rules`, `AGENTS.md`, Nowledge Mem MCP) share one `history/<stamp>/manifest.json` for atomic one-command rollback, preserving `disable-model-invocation: true` manual-trigger semantics.

### 3. Cross-Project Graph Synthesis & Subgraph OKF Harness Adapters (`synthesize` + `subgraph`)
- **Nowledge Mem high-order graph enrichment (`collider synthesize`)**: optionally consumes `communities`, `crystals`, and `bridges`, promoting only isomorphic engineering principles proven across ≥2 independent projects while isolating repo-private details.
- **Subgraph OKF exchange (`collider subgraph`)**: slices a domain subgraph into an anonymized, public-hygiene-checked OKF bundle (with optional multi-harness `--adapters`), and scans + diffs peer bundles against your local graph and canonical skills before adopting anything.

---

## Architectural Boundaries

| Layer | Owner | Owns | Does Not Own |
|---|---|---|---|
| **Long-Term Knowledge Graph** | Nowledge Mem *(optional enrichment)* | Cross-app capture, entity/relation graph, community clustering, crystals, working memory, inward self-retro drafts | External benchmark triage, three-way upstream skill merge, cross-host transactional compile & rollback |
| **Local Session Indexes** | Local Trace Stores / `deja-vu` *(optional input)* | Fast local transcript search, line blame, pre-commit restore, agent handoff | External methodology collision, pack security scanning, evidence-gated skill evolution |
| **External Methodology Collider** | **Memory Collider** | Upstream subscription & static security scan, **4-bucket pack triage**, **Upstream × Local × Traces three-way evolution**, **Subgraph OKF** export/diff, fail-closed privacy & transactional multi-host compile/rollback | Competing as a raw memory database, inward-only generic retro without external benchmarks, bulk pack installation |
| **Execution Runtime** | Claude Code / Cursor / Codex / OpenCode / OMP / Alma | Session execution, native auto-memory, repo-scoped rules | Cross-harness canonical lifecycle & external benchmark triage |

---

## Safety by Construction

Memory Collider is **local-first and fail-closed** by default. See [Key invariants](docs/reference.en.md#key-invariants) for the complete contract:

- **Upstream static security scan**: every external repo or OKF pack is scanned for hidden Unicode, pipe-to-shell commands, secret exfiltration, prompt injection, and unreviewed privilege escalation before any model reads it; executable scripts require explicit `allow_scripts` approval.
- **Fail-closed privacy gates & L1/L2 redaction**: `privacy_spaces` are locked to local models, new projects must be explicitly confirmed (`local` vs. `remote`) before any egress, and L1/L2 secret + high-entropy redaction runs before any remote LLM call or MCP payload return.
- **Anti-hallucination & anti-bloat**: machine patches use whitelisted structured `patch_ops` only with verbatim citation verification; `<!-- memory-collider:preserve -->` and `## Local Overrides` regions are strictly protected.
- **Atomic transactions & hard budgets**: two-layer optimistic locking + unified `history/<stamp>/manifest.json` rollback; `max_tokens_per_run` and `max_remote_cost_usd` caps are checked before requests leave the machine.
- **Strict CLI contracts**: `--json` emits exactly one JSON document on stdout; blocked/refused states consistently exit with code `2`.

---

## Documentation & Verification

| Document | Purpose |
|---|---|
| [docs/NORTH_STAR.md](docs/NORTH_STAR.md) | `v0.7` vision, external methodology collision thesis, capability tiering, and architectural boundaries |
| [docs/ROADMAP.md](docs/ROADMAP.md) | `v0.7` P0/P1/P2 active external-collision milestones, frozen tracks, and empirically retired hypotheses |
| [docs/examples/sample-outputs.md](docs/examples/sample-outputs.md) | Sanitized real output excerpts from `retro --upstream` triage and `synthesize` |
| [docs/reference.en.md](docs/reference.en.md) · [docs/reference.zh.md](docs/reference.zh.md) | Full CLI reference, four-target compilation contract, and key invariants |
| [AGENTS.md](AGENTS.md) | Coding-agent guardrails, stop rules, and verification gates |
| [CONTRIBUTING.md](CONTRIBUTING.md) · [SECURITY.md](SECURITY.md) | Contribution workflow and security reporting |

Run the full verification suite locally:

```bash
make check                      # gofmt, go vet, go test, phase0 unittest, -race, collider eval
make cross                      # linux/darwin/windows cross-compile
./scripts/check_public_hygiene.sh
```

## License

Released under the [MIT License](LICENSE).
