# Experiment: 2026-12-09 — Ingesting a 58-skill external pack as a benchmark

**Question.** Before building the v0.6 adoption funnel, does the current engine actually survive
a real, large, well-engineered external pack? Or does it break in ways only a real pack reveals?

**Subject.** A public, MIT-licensed multi-tier engineering pack (58 loadable skills): one hub
orchestrator with companion `playbooks/`, `references/`, `scripts/` and `worker.md`; ~33 workflow
commands; 24 near-leaf principles of 300–800 bytes each; plus repo-level `agents/` definitions.
Selected because it is the shape the funnel has to handle — not a handful of tidy templates.

**Method.** A throwaway home (`/tmp/pstack-lab/home`) with every write target redirected into the
lab, so no real host directory was touched. Then `collider sync`, `collider adopt`, and a manual
triage against the maintainer's live audit ledger and graph.

---

## What held up

1. **Sync ingested the pack in 5.5s.** 58 skills parsed, snapshotted into `cache/bases/pstack/`,
   pinned in the lockfile. No frontmatter complaints despite fields the Agent Skills spec does not
   define (`icon:`, `color:`) and a `disable-model-invocation: true` key the code has never heard of.
2. **The static security scanner earned its keep on the first real pack.** 94 findings, 2 blocking:
   - one skill's body documents `curl -fsSL … | sudo sh` (a Tailscale install line) → `pipe_to_shell`
   - one skill ships a script containing U+200D zero-width joiners → `hidden_unicode`
   Both were quarantined (nothing written to disk) and `sync` exited 2. This is exactly the
   behaviour the threat model promises, demonstrated on attacker-shaped input it had never seen.
3. **Adopt + skill-dir compilation is byte-faithful.** The canonical copy and both skill-directory
   targets keep `disable-model-invocation: true` verbatim.

## What broke — the finding that matters

**Compiling the same skill into an `AGENTS.md` target silently inverts its meaning.**

Measured, same source file, two targets:

| target | frontmatter | `disable-model-invocation: true` | what the agent sees |
|---|---|---|---|
| `claude_code` / `agents_standard` (skill dir) | preserved | preserved verbatim | a skill the harness may load on demand |
| `agents_md` (`AGENTS.md` block) | stripped | **gone** | permanent prose in the always-on preamble |
| `cursor` (`.cursor/rules/*.mdc`) | rewritten (`globs: ["**/*"]`) | **gone** | always-on global rule matching every file |

57 of the 58 skills declare `disable-model-invocation: true`. The author's intent is the opposite of
resident: read it when invoked, pay nothing otherwise. Compiled to `agents_md` or `cursor`, each one
becomes an always-in-context rule — the field that said "do not auto-load me" is the field that gets
dropped.

**Cost if someone bulk-adopted the whole pack into `AGENTS.md` (measured with collider's own
`countTokens`): 37.8k tokens of always-resident body in `mode: full` (41.9k across full `SKILL.md`
files), or 14.1k resident tokens with 26 of 58 skills silently truncated under `agents_md`'s default
300-token `guardrails_summary` cap.** That is not a nuance; it is the difference between a useful
reference library and an unusable session.

The engine cannot currently tell these apart, because `disable-model-invocation` appears **0 times**
in the codebase. It is an unknown frontmatter key that survives file copies and dies in prose
targets, and nothing reports that it died.

## Secondary observations

- **57 manual / 1 auto.** The pack is almost entirely on-demand. Any design that treats "not
  auto-triggered" as "misfiring" will misjudge essentially the whole thing.
- **The dependency graph is real but shallow in practice.** `poteto-mode` points at sibling
  `../<name>/SKILL.md` paths and a sibling `agents/` directory; with `paths: ["pstack/skills/"]` the
  `agents/` tree is simply not fetched. Adopting the hub today would ship references to files that
  were never downloaded, and nothing warns.
- **Two quarantined skills are the same two a human would want to read first.** The scanner's block
  list is effectively a "read this before trusting the pack" shortlist.

---

## Triage against the live install (4 buckets)

Evidence used: the maintainer's `audit_violations` ledger (61 rows, 27 distinct rules) and the
graph's crystals/communities.

**Bucket A — already internalized (do not install; borrow the naming).**
Local practice already matches, verified against crystals and audit verdicts:

| external principle | local evidence it is already practised |
|---|---|
| `principle-prove-it-works` | "no denominator, no claim" measurement discipline; live-replay verification instead of trusting a hit |
| `principle-make-operations-idempotent` | resumable runs keyed on stable identifiers; file-layer closures that roll back |
| `principle-explain-the-number` | reports that carry their denominators and failure counts |

**Bucket B — high-value gap (pilot 3–5).** Each maps to a measured failure, not a guess:

| external skill | the local failure it addresses | evidence |
|---|---|---|
| `principle-encode-lessons-in-structure` + `correct` | already used in one project's numbered validator, but a CLI wrapper rule elsewhere is still bypassed — **6 recorded violations of the same rule** | prose is the wrong layer; escalate recurring violations to a wrapper/lint |
| `principle-attack-the-premise` | the same gate keeps failing while successive fixes assume one premise | 27 rules violated, 9 of them ≥3× (15 ≥2×) |
| `blast-radius` | no local practice of scoping a cross-module change before editing | absent from crystals |
| `create-verification-skill` | projects with no scripted way to prove behaviour end to end | "drafts are hypotheses until replayed live" repeats in working memory |

**Bucket C — heavy / needs adaptation (defer).** `poteto-mode`, `interrogate`, `arena`, `swarm`:
multi-subagent, token-heavy, cross-skill references, and one names a proprietary plugin. `poteto-mode`
alone is 11KB of body plus companions.

**Bucket D — not applicable.** Stack-specific (`typescript-*`), media (`ketchup*`), and the two
quarantined skills until a human reads them.

**Side finding from the ledger.** One upstream skill had five sub-rules violated 4× each and a sixth
violated 3× — that is the signature of a mis-scoped skill firing too broadly, i.e. a `rule_bloat_prune`
candidate, not a missing guardrail. A funnel that only asks "what should we add" would have missed it.

---

## Conclusions fed back into the roadmap

1. **The funnel needs invocation-mode awareness before it needs anything else.** Without it, adoption
   silently converts an on-demand library into an always-on preamble, and the failure is invisible
   (the file is valid, the compile succeeds, the tests pass).
2. **Prose targets must refuse manual-invocation skills, or say what they are doing.** Either skip
   them with a named reason, or emit a bounded index that points at the skill dirs instead of
   inlining bodies.
3. **Dependency resolution has to run before adopt, not after a broken reference ships.**
4. **The security scanner is a feature, not friction** — the first real pack produced two genuine
   blocking findings, and both are things a reviewer wants to know about.
