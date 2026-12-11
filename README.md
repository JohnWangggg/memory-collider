<div align="center">

<img src="docs/assets/logo.svg" alt="Memory Collider" width="112" height="112" />

<h1>Memory Collider</h1>

<p><strong>Stop hoarding 50+ AI skills you never triage — and stop letting self-retro reinforce your blind spots.</strong><br/>
Memory Collider statically scans community <code>SKILL.md</code> packs, collides them against your real Claude Code / Cursor / OpenCode / Codex work traces, and tells you <strong>which 2–3 skills actually fill a proven gap</strong> — with fail-closed privacy, <code>## Local Overrides</code> preservation on upstream updates, and one-command rollback.</p>

<p>
  <a href="https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml"><img src="https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://github.com/JohnWangggg/memory-collider/releases"><img src="https://img.shields.io/github/v/release/JohnWangggg/memory-collider" alt="Release" /></a>
  <img src="https://img.shields.io/badge/go-1.27.5%2B-00ADD8?logo=go&logoColor=white" alt="Go 1.27.5+" />
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="MIT License" /></a>
  <a href="CONTRIBUTING.md"><img src="https://img.shields.io/badge/PRs-welcome-brightgreen.svg" alt="PRs Welcome" /></a>
</p>

<p>
  <a href="README.zh.md">中文文档</a> ·
  <a href="#see-it-in-30-seconds">See Output</a> ·
  <a href="#try-it-in-2-minutes">2-Min Quick Start</a> ·
  <a href="#tested-real-world-packs">Tested Packs</a> ·
  <a href="docs/reference.en.md#go-cli-reference">CLI Reference</a> ·
  <a href="docs/NORTH_STAR.md">North Star</a>
</p>

</div>

---

## The Problem You Already Have

1. **You starred 5 community skill repos (100+ `SKILL.md` files).** Dump them all into `.claude/skills` or `.cursor/rules` and your context bloats while conflicting rules fight each other. Leave them starred and they gather dust.
2. **Inward-only memory & AI retro tools reinforce blind spots.** Auto-memory, session search (`deja-vu`), and self-retro prompts only look at *your own past* — they keep validating smooth, zero-error habits you never questioned.
3. **Upstream skill updates wipe your local tweaks.** You adapt a community skill to your repo's conventions; the next pull overwrites your constraints.

---

## See It in 30 Seconds

Point Memory Collider at any external skill pack (as a **read-only benchmark**, never bulk-installed) and collide it against your real recent sessions:

```text
$ collider retro --upstream superpowers --space default --days 7

Scanned 15 external skills (15 clean, 0 quarantined) · 13 real sessions (13 smooth / zero-error)
Redaction: 1 sensitive span masked before LLM call

4-Bucket Pack Triage:
  PILOT NOW (high_value_gap_pilot)
    • test-driven-development  — code changes land before tests; red-green-refactor adds pre-change failure proof
    • brainstorming            — design trade-offs & implementation collapse into one turn with no reviewable doc

  ALREADY INTERNALIZED (skip to save context)
    • systematic-debugging     — failures already isolated layer-by-layer with post-fix verification
    • verification-before-completion

  NEEDS ADAPTATION (heavy_needs_adaptation)
    • executing-plans          — assumes custom workspace ledger scripts that overlap local repo conventions

  NOT APPLICABLE (skip)
    • diagnosing-superpowers   — targets bug reports specific to the upstream pack itself

Structural Escalation:
  • project:repo-cli -> escalate to lint (enforce via CI check instead of repeating prose rules)

Next step (adopt ONLY the gap you want to pilot):
  $ collider adopt superpowers/test-driven-development
```

> Full sanitized Markdown reports (including verbatim local evidence citations and cross-project `synthesize`) live in [docs/examples/sample-outputs.md](docs/examples/sample-outputs.md).

---

## Try It in 2 Minutes

**Works without Nowledge Mem** — reads local Claude Code, Cursor, OpenCode, Devin CLI, and OMP traces out of the box (Nowledge Mem is an optional high-order graph enrichment).

### 1. Install

```bash
# macOS (Homebrew cask, installs the `collider` binary)
brew install --cask johnwangggg/tap/memory-collider

# Or build from source (Go 1.27.5+, pure Go, zero CGO)
CGO_ENABLED=0 go build -o bin/collider ./cmd/collider

collider --version
```

Prebuilt `linux` / `darwin` / `windows` (`amd64` and `arm64`) archives with `checksums.txt` are available on [GitHub Releases](https://github.com/JohnWangggg/memory-collider/releases).

### 2. Initialize & Subscribe a Read-Only Benchmark Pack

```bash
collider init
```

Add any external skill repo to `~/.memory-collider/config.yaml` with `role: benchmark` (read-only — never bulk-compiled into your agent) and point `gateways` at your local or remote LLM:

```yaml
upstreams:
  - name: superpowers
    type: git
    role: benchmark
    url: https://github.com/obra/superpowers.git
    ref: main
    paths: ["skills/"]

  - name: golang-skills
    type: git
    role: benchmark
    url: https://github.com/samber/cc-skills-golang.git
    ref: main
    paths: ["skills/"]
```

Verify your setup (no tokens spent, no host files modified):

```bash
collider doctor
```

### 3. Scan, Collide, Pilot & Roll Back Anytime

```bash
# 1. Sync & statically security-scan external packs before any model reads them
collider sync

# 2. Run 4-bucket triage against your real work traces (large 40+ skill packs auto-batch)
collider retro --upstream superpowers --days 7 --out retro-superpowers.md

# 3. Selectively adopt ONE high-value gap (use --normalize-metadata for packs with nested YAML metadata)
collider adopt superpowers/test-driven-development

# 4. Evolve safely when upstream updates (preserves ## Local Overrides) & roll back in one command
collider collide --days 7
collider apply latest
collider rollback <stamp>
```

<details>
<summary><strong>More workflows: Cross-Project Graph Synthesis, Subgraph OKF Exchange & Zero-Config Preview</strong></summary>

```bash
# Distill cross-project principles from Nowledge Mem (>=2 independent projects)
collider synthesize --space default --min-projects 2 --out synthesis.md

# Export an anonymized domain Subgraph OKF bundle (+ matching canonical skills & multi-harness adapters)
collider subgraph export --space default --community storage --include-skills --adapters --out ./bundle

# Security-scan & diff a peer OKF bundle against your own graph & canonical skills
collider subgraph diff ./peer-bundle --space default --out diff.md

# Lightweight zero-config local preview helper (no config.yaml, 0 persistent writes)
collider retro --input ./notes/session-export.txt --json
collider retro --current-project --source opencode --json
```

</details>

Full command surface, config schema, and target specs live in the [Go CLI reference](docs/reference.en.md#go-cli-reference).

---

## Tested Real-World Packs & Harnesses

Verified end-to-end in `v0.7.0` with zero silent drops on community frontmatter variations and mandatory static security scanning before any LLM call:

| Community Skill Pack | Verified Highlights |
|---|---|
| [obra/superpowers](https://github.com/obra/superpowers) | 4-bucket triage across TDD, brainstorming, systematic debugging & planning |
| [anthropics/skills](https://github.com/anthropics/skills) | Clean scan & triage across official reference skills |
| [trailofbits/skills](https://github.com/trailofbits/skills) | Multi-plugin sparse checkout (`differential-review`, `sharp-edges`, `variant-analysis`, …) |
| [samber/cc-skills-golang](https://github.com/samber/cc-skills-golang) | Tolerates nested YAML `metadata`; **46 skills auto-batched** in `<=16`-skill chunks within budget |
| [mattpocock/skills](https://github.com/mattpocock/skills) | Real-world TypeScript & engineering workflow skills |
| [twostraws/SwiftUI-Agent-Skill](https://github.com/twostraws/SwiftUI-Agent-Skill) | SwiftUI best-practice pack compatibility |

- **Trace inputs (read-only):** Claude Code · Cursor · OpenCode · Devin CLI · OMP · Nowledge Mem *(optional graph enrichment)*
- **Compile targets (transactional, single rollback manifest):** `.claude/skills` · `.agents/skills` (Codex / cross-agent standard) · `.cursor/rules` · `AGENTS.md` · Nowledge Mem MCP

---

## Why Not Just Auto-Memory or Bulk-Installing Skills?

| Dimension | Inward-Only Memory & Self-Retro | Bulk-Installing Skill Packs | **Memory Collider** |
|---|---|---|---|
| **Breaks Blind Spots** | Reinforces smooth, zero-error habits | Dumps unverified prose without checking fit | Collides **external expert packs** against your **real work traces & local rules** |
| **Context Discipline** | Summarizes past notes | Bloats prompt with redundant or irrelevant skills | **4-Bucket Progressive Triage**: skips `already_internalized` & `not_applicable`, pilots only proven gaps |
| **Upstream Evolution** | No upstream awareness | Next sync overwrites your local tweaks | **Upstream × Local Override × Real Traces** three-way merge preserving `## Local Overrides` |
| **Security & Privacy** | Unchecked prose or host-dependent | Untrusted third-party instructions | **Mandatory static security scan** before LLM call, verbatim evidence gates, L1/L2 redaction, fail-closed privacy |
| **Write & Rollback** | Silent appends or manual edits | Irreversible file sprawl | **Reviewed transactional `apply`** across hosts + single-stamp atomic `rollback` |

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

### Core Capabilities

1. **External Pack Subscription, Static Security Scan & 4-Bucket Triage (`sync` + `retro --upstream`)**
   - Subscribes `git`, `local_dir`, `raw_url`, and `okf` sources as `role: benchmark` (never bulk-compiled).
   - Runs `internal/upstream/scan.go` (blocking hidden Unicode, pipe-to-shell commands, secret exfiltration, prompt injection, and unreviewed privilege escalation) before any model reads external text, while tolerating benign nested YAML `metadata` in real community packs.
   - Automatically batches large 40+ skill packs into compact chunks with deduplication and Anti-Fluff gating, and recommends escalating recurring prose failures structurally (**Architecture → Types → Lint → Test → Prose Rule**).
2. **Upstream-Aware Three-Way Evolution & Transactional Compile (`adopt` / `collide` / `apply` / `rollback`)**
   - Consumes 6 trace sources with UUID deduplication and structured tool-error signals; merges upstream improvements without overwriting `<!-- memory-collider:preserve -->` or `## Local Overrides` (`## 本地覆盖`).
   - Compiles across targets per [the four-target compilation contract](docs/reference.en.md#the-four-target-compilation-contract) with one unified `history/<stamp>/manifest.json` for atomic rollback, preserving `disable-model-invocation: true` manual-trigger semantics.
3. **Cross-Project Graph Synthesis & Subgraph OKF Exchange (`synthesize` + `subgraph`)**
   - Optionally consumes Nowledge Mem `communities`, `crystals`, and `bridges` to promote only cross-project principles (≥2 independent projects) while isolating repo-private details.
   - Exports anonymized, public-hygiene-checked **Subgraph OKF** bundles (`--include-skills`, `--adapters`) and diffs peer bundles against your local graph and canonical skills before adopting anything.

---

## Safety by Construction

Memory Collider is **local-first and fail-closed** by default. See [Key invariants](docs/reference.en.md#key-invariants) for the complete contract:

- **Upstream static security scan**: every external repo or OKF pack is statically scanned before any model reads it; executable scripts require explicit `allow_scripts` approval.
- **Fail-closed privacy gates & L1/L2 redaction**: `privacy_spaces` stay locked to local models, new projects require explicit confirmation (`local` vs. `remote`) before egress, and L1/L2 secret + high-entropy redaction runs before every remote LLM call or MCP payload return.
- **Anti-hallucination & anti-bloat**: machine patches use whitelisted structured `patch_ops` only with verbatim citation verification; preserve zones are strictly protected.
- **Atomic transactions & hard budgets**: two-layer optimistic locking + unified `history/<stamp>/manifest.json` rollback; `max_tokens_per_run` and `max_remote_cost_usd` are enforced before outbound requests.
- **Strict CLI contracts**: `--json` emits exactly one JSON document on stdout; blocked/refused states consistently exit with code `2`.

<details>
<summary><strong>Architectural Boundaries (How Memory Collider fits alongside Nowledge Mem, deja-vu & Coding Harnesses)</strong></summary>

| Layer | Owner | Owns | Does Not Own |
|---|---|---|---|
| **Long-Term Knowledge Graph** | Nowledge Mem *(optional enrichment)* | Cross-app capture, entity/relation graph, community clustering, crystals, working memory, inward self-retro drafts | External benchmark triage, three-way upstream skill merge, cross-host transactional compile & rollback |
| **Local Session Indexes** | Local Trace Stores / `deja-vu` *(optional input)* | Fast local transcript search, line blame, pre-commit restore, agent handoff | External methodology collision, pack security scanning, evidence-gated skill evolution |
| **External Methodology Collider** | **Memory Collider** | Upstream subscription & static security scan, **4-bucket pack triage**, **Upstream × Local × Traces three-way evolution**, **Subgraph OKF** export/diff, fail-closed privacy & transactional multi-host compile/rollback | Competing as a raw memory database, inward-only generic retro without external benchmarks, bulk pack installation |
| **Execution Runtime** | Claude Code / Cursor / Codex / OpenCode / OMP / Alma | Session execution, native auto-memory, repo-scoped rules | Cross-harness canonical lifecycle & external benchmark triage |

</details>

---

## Documentation & Verification

| Document | Purpose |
|---|---|
| [docs/NORTH_STAR.md](docs/NORTH_STAR.md) | `v0.7` vision, external methodology collision thesis, capability tiering, and architectural boundaries |
| [docs/ROADMAP.md](docs/ROADMAP.md) | `v0.7` P0/P1/P2 shipped milestones, frozen tracks, and empirically retired hypotheses |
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
