# Memory Collider — North Star & Product Architecture

> **Status:** Active North Star Specification (`v0.6+`)
>
> **Companion Docs:** [`AGENTS.md`](../AGENTS.md) · [`docs/ROADMAP.md`](ROADMAP.md) · [`v0.5 Drift Audit (archived)`](archive/v0.5-drift-audit.md)

---

## 1. The Core Problem

Personal AI memory tools (such as **Nowledge Mem**) are becoming very good at capturing cross-tool sessions, building entity/relation graphs, clustering communities, and distilling local memories. Yet personal memory alone hits a structural ceiling:

1. **The Local Optimum Trap (Echo Chamber of Past Habits)**
   A system that only distills rules from a user's own history reinforces how that user *already* works. If a workflow is suboptimal yet runs without throwing errors (e.g., skipping design framing, writing tests only after shipping, validating with incomplete baselines), reactive self-distillation never challenges it — it fossilizes mediocrity into muscle memory.
2. **Passive Skill Marketplaces Don't Change Behavior**
   Static skill repositories solve distribution ("download someone else's `SKILL.md`"), not behavioral adoption. Users accumulate rules they never trigger, accumulate conflicts, and get zero feedback linking external methodologies to their own real habits.
3. **Siloed Memory & Multi-Harness Fragmentation**
   Hard-won engineering principles remain trapped inside single-project threads and cannot easily compound into new projects, be packaged as portable domain knowledge slices, or compile cleanly across heterogeneous harnesses (Claude Code, Cursor, Codex, OpenCode, OMP, Alma).

**Memory Collider exists to close this gap:** sit **above** the personal knowledge graph and **between** external high-bar methodologies and local coding harnesses, turning passive accumulated memory into **cross-project compounding leverage** and **evidence-backed cognitive upgrades**.

---

## 2. The Three-Layer Memory Value Model

Extracting value from personal agent memory spans three progressively higher-leverage layers:

| Layer | Name | Mechanism | Status in Memory Collider |
|---|---|---|---|
| **Layer 1** | **Reactive Guardrails** *(Error Bandaids)* | Capture friction/error traces → gatekeep verbatim citations → apply small rollback-able patches to local skills or project `AGENTS.md`. | **Shipped (`v0.1–v0.5.52`)** — Maintenance mode only. Keep safety floor intact; do not spend primary effort here. |
| **Layer 2** | **Cross-Project Compounding** *(Graph-First Synthesis & Subgraph Exchange)* | Consume high-order knowledge-graph structures (`communities`, `crystals`, `bridge nodes`, `evolution chains`) to extract isomorphic engineering principles repeated across **≥2 independent projects**, strip project-private nouns, and package portable skills or **Subgraph OKF → Harness Adapter** bundles. | **v0.6 Primary Focus** |
| **Layer 3** | **External Cognitive Collision** *(Breaking the Local Optimum)* | Collide a user's real domain working patterns — **including smooth, zero-error recurring routines** — against curated external methodology benchmarks and peer domain OKF packs, surfacing structural blind spots, workflow gaps, and upstream-aware three-way skill evolution. | **v0.6 Primary Focus** |

**Key strategic rule:** `v0.5` built an industrial-strength foundation for Layer 1. `v0.6` shifts primary engineering investment to **Layer 2 and Layer 3**.

---

## 3. Dual Output Modes (Escaping the "One-Line Patch Only" Straitjacket)

`v0.5` restricted every collision output to a narrow, machine-applicable micro-patch (`patch_ops` against an existing `SKILL.md` or a single-line rule append). That works well for Layer 1 guardrails, but structurally blocks Layer 2 and Layer 3 insights.

From `v0.6` onward, Memory Collider explicitly supports **two coexisting output modes**:

### Mode A — Gated Machine Patch *(Layer 1 + Confirmed Skill Evolution)*
- **Purpose:** Precision edits to canonical skills or project rules after verified friction, rule audit violation, or accepted three-way upgrade.
- **Guardrails:** Whitelisted `patch_ops` only, verbatim evidence citation gatekeeper, preserve-zone integrity, atomic transactional writes + unified `history/<stamp>/manifest.json` rollback.

### Mode B — Cognitive Diff / Workflow Retro *(Layer 2 + Layer 3)*
- **Purpose:** Periodic, human-first diagnostic report designed to trigger genuine workflow upgrades rather than micro-edits. Answers four concrete questions:
  1. **Benchmark Gap:** Where do recurring local habits (across communities and recent sessions, including error-free routines) diverge structurally from high-bar external benchmarks?
  2. **Cross-Project Crystallization:** Which engineering principles have independently appeared across ≥2 distinct projects and are ready to be promoted into clean, portable skills?
  3. **Rule Hygiene & Demotion:** Which existing global rules are polluted by single-project details, outdated, or permanently `unobserved` and should be demoted or pruned?
  4. **Subgraph Packaging Readiness:** Which domain communities have mature crystals/procedures ready to slice into an anonymized **Subgraph OKF** bundle?
- **Anti-Fluff Circuit Breaker (Still Mandatory):** Mode B is **never** allowed to emit generic textbook advice ("write more tests", "review code carefully"). Every finding must cite **≥2 concrete local evidence pointers** (communities, crystals, or real threads) paired with an explicit contrast against a specific external benchmark clause or peer OKF artifact. When no genuine structural gap exists, emit nothing.

---

## 4. Architectural Boundaries & Division of Labor

Memory Collider is **harness-agnostic** and **memory-store complementary**. Nowledge Mem is the primary graph-native adapter, while local session logs and generic OKF packs remain supported so the tool works across stacks.

| System | Owns | Must NOT Be Duplicated By Memory Collider |
|---|---|---|
| **Nowledge Mem** *(or equivalent graph memory store)* | Conversation capture, entity/relation extraction, community clustering, crystal synthesis, memory versioning, native single-memory skill drafting | Do not build a competing raw memory DB or scrape individual flat memories one-by-one into ad-hoc summaries (`trial harvest` anti-pattern). **Consume graph abstractions (`communities`, `crystals`, `bridges`, `evolves`).** |
| **Static Skill Installers / Marketplaces** | Package discovery, one-click static installation | Memory Collider starts *after* subscription: diffing external benchmarks against live behavior, three-way evolution, and multi-target compilation. |
| **Coding Harnesses & Runtime Hooks** *(Claude Code, Cursor, Codex, OpenCode, OMP, Alma)* | Live session execution, prompt routing, realtime pre/post tool blocking | Memory Collider does not sit in the realtime tool-execution hot path; it curates, collides, compiles, and audits the long-lived rules and knowledge artifacts harnesses load. |
| **Memory Collider** | Graph-level cross-project methodology synthesis, benchmark-driven Workflow Retro / Cognitive Diff, Subgraph OKF export & community-vs-OKF diff, upstream-aware 3-way evolution, privacy-gated multi-harness compilation & rollback | Everything above is out of scope unless explicitly needed as an adapter interface. |

---

## 5. Progressive Adoption Funnel & Dual Uplift (Agent + Human)

Real-world high-bar engineering packs (for example, multi-tier open-source suites such as `cursor/plugins/pstack`, which combine hub orchestrators, dozens of workflow commands, and concise leaf principles) **must never be bulk-installed directly into every local harness**. Doing so bloats context windows, breaks cross-harness dependencies, and duplicates habits the user has already internalized.

Memory Collider therefore enforces a **4-stage progressive funnel** for external skill packs:

1. **`benchmark` (Reference Pool Only):** Subscribe and statically scan (`internal/upstream/scan.go`), keeping the pack strictly in the cache as a high-bar external rubric — **zero target compilation, zero routine audit rotation**.
2. **4-Bucket Onboarding Triage (`collider retro --upstream <name>`):** Collide the pack against the user's `GraphSnapshot` (communities + crystals + existing canonical skills) and classify every entry into four buckets:
   - **Already Internalized:** The user already practices this principle across projects; do not install a duplicate — borrow sharper naming or edge boundaries to refine local cross-project skills.
   - **High-Value Gap (Initial Pilot, 3–5 standalone items):** Directly targets a verified behavioral blind spot and has zero broken host dependencies.
   - **Heavy / Needs Adaptation (Defer):** Multi-agent orchestrators, high-token hubs, or skills coupled to a specific harness/plugin that require explicit adaptation before adoption.
   - **Not Applicable (Ignore):** Mismatched tech stack or irrelevant workflow.
3. **`pilot` (Small-Batch Observation):** Adopt only the 3–5 high-value standalone skills (stripping host-specific coupling if needed), compile to active targets, and observe real usage over 1–2 weeks.
4. **`active` or `retired`:** Skills that demonstrably reduce rework or sharpen decisions graduate into `active` three-way upstream evolution; unused ones roll back cleanly.

### Dual Uplift: Upgrading Both the Agent and the Human

- **Upgrading Agents:** Install verified standalone workflows and verification-skill generators across harnesses, and follow the **Structural Escalation Ladder** for recurring violations: **Architecture → Types → Lint / Static Check → Regression Test → Prose Rule**. When `audit_violations` / `recurrences` show the same rule failing repeatedly, recommend encoding the constraint structurally rather than adding more Markdown text.
- **Upgrading the Human Operator:** High-bar packs are equally valuable as a **concise steering vocabulary** (short named principles the human can invoke mid-task instead of writing paragraphs) and as an external mirror in periodic Workflow Retros that exposes blind spots in how tasks are framed, decomposed, and verified.

### Structural Realities of External Skill Packs (Design Constraints)

Testing this model against real multi-tier packs exposes three mandatory engine constraints:

1. **Packs Are Dependency Graphs, Not Isolated Files:** Hub orchestrators often reference sibling skills (`../<name>/SKILL.md`), companion `agents/` definitions, `scripts/`, or third-party plugins. Adopting one skill without analyzing its dependency graph causes silent broken links.
2. **Manual-Invocation Semantics (`disable-model-invocation: true`):** Well-engineered packs intentionally disable automatic model invocation on many commands and leaf principles to protect context budgets. Memory Collider must respect this flag — never proposing spurious `trigger_mismatch` edits or auto-pruning manual skills for being `unobserved` in passive transcripts.
3. **Harness Portability & Coupling:** Upstream packs often hardcode single-harness paths (e.g., `.cursor/skills/`, harness-specific rules files, or proprietary plugins). Memory Collider must detect host coupling during sync/triage and isolate local portability adaptations inside preserve zones so upstream three-way merges remain safe.

---

## 6. High-Level v0.6 Data Flow

```text
  External Benchmarks & Peer Knowledge             Local Knowledge Graph & Real Sessions
  ────────────────────────────────────             ─────────────────────────────────────
  • Curated engineering playbooks                  • Nowledge Mem Graph APIs:
    (e.g., debugging, TDD, verification)             communities, crystals, bridges, evolves
  • Peer Subgraph OKF bundles                      • Multi-harness session traces (6 sources)
  • Tracked upstream SKILL.md repos                • Canonical skills & local overrides
                  │                                                  │
                  ▼                                                  ▼
     Static Security Scan + Lockfile                 Privacy Fail-Closed Gate + L1/L2 Redact
                  │                                                  │
                  └───────────────────────┬──────────────────────────┘
                                          ▼
                   ┌──────────────────────────────────────────────┐
                   │        Dual-Mode Value Activation Core       │
                   ├──────────────────────────────────────────────┤
                   │ 1. Cross-Project Synthesis (Layer 2)         │
                   │    ≥2 projects/communities → portable skill  │
                   │ 2. Cognitive Collision / Retro (Layer 3)     │
                   │    habits (incl. zero-error) vs benchmarks   │
                   │ 3. Reactive Friction Collide (Layer 1, kept) │
                   │    error traces → gated patch_ops            │
                   │ 4. Subgraph OKF Export & Diff (Layer 2/3)    │
                   │    community slice ↔ anonymized OKF adapter  │
                   └──────────────────────┬───────────────────────┘
                                          ▼
            Human Review → Transactional Multi-Harness Compile & Rollback
            (.claude/skills · .agents/skills · .cursor/rules · AGENTS.md · Mem MCP)
```

---

## 7. North Star Success Metrics (`v0.6`)

Unit-test counts and anti-hallucination safety passes are necessary **guardrails**, never proof of product value. `v0.6` work must be evaluated against these five outcome metrics:

1. **Graph Abstraction Utilization:** `communities`, `crystals`, `bridge nodes`, and `evolution chains` actively feed synthesis, retro, and Stage 2 collision (v0.5 baseline: `0` graph API calls; crystals excluded from Stage 2).
2. **Cross-Project Purity & Compounding:** Every promoted cross-project skill cites **≥2 independent projects/communities** and passes a zero-project-leak check (no single-repo identifiers, paths, color hexes, or app IDs in global skills).
3. **Accepted Cognitive / Benchmark Upgrades:** Non-zero, user-accepted workflow upgrades or upstream methodology adoptions from real-world runs (v0.5 dogfooding baseline: `0 / 13` accepted proposals).
4. **Audit Signal-to-Noise Ratio:** Material drop in `unobserved` audit churn by scoping audits to bound/relevant skills instead of rotating unbound template packs (v0.5 dogfooding baseline: `94.5% unobserved`).
5. **Subgraph OKF Round-Trip:** Ability to export a clean, anonymized domain Subgraph OKF bundle from a local community, compile it for target harnesses, and diff an external domain OKF pack against a local community with grounded evidence.
