# Memory Collider Reference

Full details of commands, the compilation contract, and the invariants. Read the [README](../README.md) quick start first; come back here for exact semantics.

## Contents

- [CLI reference](#go-cli-reference)
- [The four-target compilation contract](#the-four-target-compilation-contract)
- [Key invariants](#key-invariants)
- [Working alongside magpie library](#working-alongside-magpie-library-optional)

## Go CLI reference

```bash
go build -o bin/collider ./cmd/collider          # or go run ./cmd/collider ...
export MEMORY_COLLIDER_HOME=~/.memory-collider # this is the default
export MEMORY_COLLIDER_REMOTE_KEY=...     # config only stores ${ENV_VAR}, never plaintext
```

1. `collider init` — creates `~/.memory-collider/` (0700, files 0600), writes `config.yaml` / `redaction.yaml` / `bindings.yaml`, and inventories `~/.claude/skills` (symlinks are recorded, never followed). **Nothing is written to host directories**: the thin-trigger `SKILL.md` is only installed explicitly via `collider trigger install`.
2. `collider doctor` — validates config and gateways: the local gateway gets a real TCP probe; the remote one only checks whether `${VAR}` is set; `nowledge_mem` performs a single MCP `initialize` against the endpoint (no content read, no tokens spent) — if the endpoint is unreachable but `nmem` is on PATH it degrades to a warn. It actually **parses every ledger and store** — `outcomes`, `audit-verdicts`, `audit-violations`, `trial-ledger`, `watermarks`, `decision-ledger`, `project-registry` and the recurrence log — because those are what `outcome`, `trial status` and `history` read, and a corrupt one makes those commands fail (`outcome` exits 2, `trial status` exits 1). A healthy home prints one line, `state  every ledger and store parses`. The table is guarded by a test: `TestDoctorCoversEveryHomeLoader` enumerates every `func X(home string) (T, error)` loader outside `cli` and fails the build when one is unregistered — the "a file grew a reader and the diagnosis did not" class is a compile-time problem now, not a habit. The team manifest separates absent (warn) from unreadable (fail). It also **loads** the two files every run depends on — `redaction.yaml` (a custom regex that does not compile is a fail: a dictionary that cannot be compiled is not a reason to mask less, and every masking command stops) and `bindings.yaml` (a corrupt table blocks `adopt`) — it also checks where each managed skill would actually land (`<target dir>/<name>`), not just the target directory — the directory can be ordinary while the skill inside it is a symlink into someone else's package cache, which is exactly what `compile.Plan` skips; and its skill check reads every SKILL.md under `canonical/` and `cache/bases/` and names — as a warn — the ones a loader would drop silently (unparseable frontmatter, or `name`/`description`/`compatibility` out of bounds). Any `FAIL` means exit code 2. `--json` emits one document — `{home, checks:[{name,status,detail}], summary:{ok,warn,fail}}` — and a failing check still emits it, with exit code 2.
3. Add subscriptions in `config.yaml`:

```yaml
upstreams:
  - name: anthropic-skills
    type: git                 # git | local_dir | raw_url | okf
    url: git@github.com:org/skills.git
    ref: main
    paths: ["skills/"]        # sparse-checkout; spellings are normalized ("skills/" and "./skills" are equivalent)
    tags: [ai-skill]          # optional: only sync skills whose frontmatter hits these tags (a must when the note repo mixes prose and skills)

  - name: team-pack
    type: okf                             # Open Knowledge Format knowledge pack (v0.2)
    role: benchmark                       # optional: active (default) | benchmark (retro/triage only; never bulk-compiled or passively audited) | pilot | ignored
    path: ~/Notes/knowledge               # pack root, needs index.md or okf.yaml
    paths: ["guardrails", "playbooks"]    # optional; scan only these subdirectories
```

> Note: skills declaring `disable-model-invocation: true` are explicitly refused on always-on targets (`agents_md`, `cursor`) rather than silently inlined as always-on rules, and are preserved verbatim on skill-dir targets; `collide` and `audit` never emit false `trigger_mismatch` or passive `unobserved` prune penalties for them. Flat single-memory `collider trial harvest` is marked legacy — prefer `collider synthesize` for cross-project synthesis.

4. `collider sync` — four upstream types: `git` (shallow clone + sparse checkout), `local_dir`, `raw_url` (with ETag, 304 means zero parsing), `okf` (Open Knowledge Format pack). OKF only compiles notes with `type: procedure|playbook|guardrail|rule` whose `status` is not `draft|deprecated` into skills, and **automatically follows one hop of relative Markdown links** so referenced files come along (`[checklist](../references/checklist.md)` lands in `references/` too); links escaping the pack root are always dropped — files outside the pack are not part of the pack. Snapshots go to `cache/bases/<upstream>/<skill>/`, locks to `lockfile.json` (commit/etag). Hidden Unicode, pipe-to-shell execution, secret exfiltration, or prompt injection means **blocking** (exit code 2).
5. `collider collide` — six trace sources: Nowledge Mem (MCP preferred, degrades to the `nmem` CLI when the endpoint is unreachable) + local Claude Code session logs (`.jsonl` within `--days` under `local_sources.claude_code.logs_dir`) + the opencode session database (`local_sources.opencode.db_path`, opened read-only) + the Cursor composer database (`local_sources.cursor.db_path`, internal P2 format, only bubble type/text/tool status extracted) + the Devin CLI session database (`local_sources.devin.db_path`, a tree store: streaming rewrites resolve to the newest row per node, the thread is linearized by walking the main chain back from its leaf, abandoned branches never enter) + the omp session logs (`local_sources.omp.dir`, one JSONL per session under each project directory: events form a tree by parentId written append-only, so the thread is linearized by walking the parent chain back from the file's last id and rewound-away branches never enter; `toolResult.isError` is a structured fact and the session line's `cwd` is direct project attribution). The same session seen by multiple sources is deduped and merged by Session UUID / opencode's `ses_<base62>` token (case-insensitive), keeping the copy with structured tool status. opencode and devin are the tool-error sources that **don't require guessing** (`state.status` / `tool_call_state` structured end status — failures are facts, not inferences from prose); devin is also the only local source whose project attribution needs no inference at all (`sessions.working_directory` is a direct column, so cursor's unattributed-thread problem does not exist). opencode's measured precision: in one session exactly 2 errors pinpointed among 200 messages, with tool names `bash 77 / edit 42 / write 16`. opencode's own pipeline failures (`[Permission] … permission service is unreachable`, `[HookProxy] … HTTP 503`) do not count as tool failures — the Stage 1 prompt already excludes external force majeure, and counting them as friction would only buy calls destined to return empty clusters. Stage 0 friction screening (reads the whole thread, not just the head) → Stage 1 friction-cluster extraction → Stage 2 collision against recalled skills → Stage 2.5 validation (type whitelist / citations traceable / patch applicable / preserve zones intact / budget). Output is written as `reports/collide-<UTC>.json` plus a same-named `.md` sibling (same report, same moment — humans read the `.md`, machines read the `.json`; `collider apply` only accepts the `.json`), and appended to `state/decisions.jsonl`. Consumed progress is recorded in `state/watermarks.json` (`(adapter, space, thread_id, last_message_index)`), so the `--days` sliding window never re-extracts the same old conversations; `--all` re-reads explicitly.

```bash
collider collide --days 7 --space default          # trace source: Nowledge Mem MCP first, degrade to nmem CLI if unreachable
collider collide --session ~/.claude/projects/<p>/<id>.jsonl
collider collide --stage1-only                      # just look at the friction clusters
collider collide --dry-run                          # estimate only: pending session count / Stage 1 & 2 token and cost, zero requests sent; unpriced remote cost is shown as unknown rather than $0
collider collide --inspect-redaction                # L4 pre-egress audit: print the post-L1/L2-redaction text that would actually be sent
collider collide --from-stage1 <checkpoint>         # run Stage 2 after manual confirmation (no trace re-read, only Stage 2 cost)
collider collide --all                              # re-read ignoring watermarks
collider collide --debug-unsafe                     # dump request bodies to stderr (the only switch that allows conversation text into logs)
collider collide --trace-window 600                 # read only the newest 600 messages per thread (0 = whole thread); friction is at the tail, not the head
collider collide --source opencode,cursor           # read only these source families (nowledge_mem / claude_code / opencode / cursor / devin / omp); omp, like cursor, is both a Mem source tag and a local store — `--source omp` reads both and dedup folds them by UUID
collider collide --project ~/code/go-crawler        # only touch threads whose working directory is inside this project; title-type hints don't count, see below
```

`--project` filters on a thread's `project_hint`: Claude Code records the session `cwd`; opencode and Nowledge Mem record human-written titles. **Only absolute paths participate in matching** (`~` is expanded, compared as a directory prefix after `EvalSymlinks`, so `repo-old` does not match `repo`); titles are not paths, so they never count — otherwise one "fix the crawler bug" title would pull unrelated sessions into the project. Filtering runs **before** dedup; when nothing survives, exit code is 0 with `N outside it, M with no path hint`: an empty result must distinguish "this project hit no friction" from "these threads never recorded a path".

To enable the opencode source (`local_sources.opencode.enabled: true`; `collider doctor`'s `opencode` line reports session count for the last 7 days):

```yaml
local_sources:
  opencode:
    enabled: true
    db_path: ~/.local/share/opencode/opencode.db
  cursor:                                   # optional; internal format, parse failures skip without aborting
    enabled: true
    db_path: ~/Library/Application Support/Cursor/User/globalStorage/state.vscdb
  devin:                                    # optional; Devin CLI sessions.db — structured tool status + working-directory attribution
    enabled: true
    db_path: ~/.local/share/devin/cli/sessions.db
  omp:                                      # optional; omp session-log directory — structured isError + direct cwd attribution
    enabled: true
    dir: ~/.omp/agent/sessions
```

- `collider synthesize` — consumes a Nowledge Mem graph snapshot (`communities`, `crystals`, `bridges`) to distill isomorphic engineering methodologies repeated across at least two independent projects/communities, enforcing the Portability & Scope Separation Gate (rejecting repo-local paths, bundle IDs, color hexes, product-specific APIs, and project names from global skills, and routing single-project rules to `project:<id>`). After human review, `--adopt` writes canonical skills and compiles targets transactionally with unified `collider rollback <stamp>` support:

```bash
collider synthesize --space default --min-projects 2 --communities 20 --crystals 20 --bridges 10
collider synthesize --input snapshot.json --out synthesis.md --json
collider synthesize --input snapshot.json --adopt --select atomic-manifest-writes --dry-run
collider synthesize --input snapshot.json --adopt --yes --force
```

- `collider retro` — Mode B External Pack Triage & Cognitive Diff:
  - **Primary: External Pack Triage & Cognitive Diff (`--upstream <pack>` / `--benchmark <path>` / `--full`)**: pass `--upstream <pack>` or `--benchmark <path>` directly (no redundant `--full` needed), or pass `--full` to run across all cached packs with optional `--graph`, `--sessions`, `--emit-report`, `--out`, and `--space`; runs every external benchmark through `internal/upstream/scan.go` before any LLM call, tolerates benign nested YAML metadata in read-only community `SKILL.md` packs, and enforces the Anti-Fluff Verification Gate (requiring ≥2 independent grounded local citations + verbatim quote and external benchmark anchor, emitting a quiet report when no genuine gaps exist).
  - **Retained Utility Mode: Zero-Mem Local Preview / Single-Step Helper (bare / `--input <file>` / `--stdin` / `--current-project --source opencode` / `--gateway <local-name>`)**: works without `config.yaml` or Nowledge Mem with 0 persistent writes and stdout-only output (rejects `--out`). Bare `collider retro` returns `insufficient_evidence` immediately without reading stdin, probing sources, or touching the network; explicit UTF-8 text, `retro-input/v1` JSON, or `--current-project --source opencode` (strict canonical exact-directory match with zero SQLite WAL sidecar creation) defaults to a zero-network local preview (no raw text echo, preserves middle-of-thread rework spans and L1/L2 redaction stats). With an explicit local loopback `--gateway`, collides against the pinned `rework-v1` rubric to emit at most one verbatim-verified single-step card or an explicit silence status (`insufficient_evidence` / `blocked_by_privacy` / `no_worthwhile_change`); remote/non-loopback gateways always fail closed with `blocked_by_privacy` (exit code `2`).

```bash
collider retro --upstream superpowers --space default --out retro-superpowers.md
collider retro --upstream superpowers --graph snapshot.json --sessions sessions.json --emit-report upgrades.json --json
collider retro --full --space default --source claude-code,omp,cursor --days 7 --benchmark ./playbooks/tdd.md --out retro.md
collider retro --json
collider retro --input ./notes/pr-rework.txt --json
collider retro --current-project --source opencode --json
cat ./notes/pr-rework.txt | collider retro --stdin --gateway local-ollama --json
```

- `collider subgraph` — Subgraph OKF export, multi-harness adapter packaging, and peer OKF diffing:
  - `collider subgraph export`: slices a graph snapshot by `--community`, `--label`, `--entity`, or `--space`, enforces mandatory L1/L2 redaction, private-path scrubbing, and fail-closed public-hygiene checks, writes a self-contained OKF bundle (`index.md`, `crystals/`, `procedures/`, `skills/`), optionally includes matching global canonical skills with `--include-skills` (excluding `user-preferences`), and with `--adapters` compiles a multi-harness adapter directory (`.claude/skills`, `.cursor/rules`, `AGENTS.md`).
  - `collider subgraph diff`: scans a peer OKF bundle through `internal/upstream/scan.go` and structurally compares it against local graph communities and canonical skills to separate missing high-value procedures, already-covered practices, and local environment conflicts:

```bash
collider subgraph export --space default --community storage --label reliability --entity atomic --graph snapshot.json --out ./bundle --include-skills --adapters --json
collider subgraph diff ./peer-bundle --space default --graph snapshot.json --semantic --out diff.md --json
```

6. `collider apply [report]` — writes `canonical/` and **compiles to the four targets**. Before writing, target files are re-hashed: if someone changed them after the report was generated, the write is refused (exit code 2). Every overwritten file is backed up first, and **canonical and the four targets share one `history/<stamp>/manifest.json`** — two stamps would mean `collider rollback` could only restore half, and the half left behind is exactly the patched half. When the report is empty — or there is none yet — and `canonical/` is ahead of its targets, `apply` finishes that pending compile and returns 0: that is the drift `collider status` prints as `N file(s) to compile; run `collider apply``, and before this the advice ended at `no reports yet`. A `--filter` / `--only` / `--id` run does not do it: an explicit selection must not quietly compile the whole tree.
   Interactive review is a bubbletea TUI by default: at terminal width ≥96 columns it switches to **two panes** (list on the left, details and colored diff on the right); list rows use single characters `· / + / - / ~` for pending/accept/skip/ignore, guaranteeing one entry per line without wrapping misalignment; narrow terminals fall back to a single pane. `--gui` reviews in the native desktop window instead: the same pre-rendered `Item` values and the same accept / skip / ignore / mem / hand-edit semantics, with the GUI only displaying and returning Decisions; the ledger, backups and compilation remain owned by the `apply` caller.

```bash
collider adopt <path>              # adopt an existing skill (SKILL.md plus its references/ go into canonical/)
collider apply latest              # the newest report
collider apply reports/x.json --only systematic-debugging --dry-run
collider apply latest --yes --filter severity=high        # accept only high-severity collisions (for CI)
collider apply latest --yes --min-severity medium --filter type=missing_guardrail
collider apply latest --gui                              # native-window review; unreviewed rows remain pending, never silent skips
```

`--filter` keys are a closed set: `severity / type / skill / project`, repeatable: same keys OR together, different keys AND together; `--min-severity` is a threshold intersected with `--filter severity=` (writing both means both constraints must hold). A misspelled key, an empty value, or a misspelled severity or collision type is an error, never silently ignored — silent pass-through would turn `--filter serveity=high` into "accept everything". When the filters (or `--only`) select nothing, exit code 2 with the conditions echoed back: in scripts, "nothing matched" and "ran fine, no changes" must be distinguishable.

7. `collider adopt <path>` — formally bring a hand-maintained skill or external symlink under management: validate frontmatter → copy into `canonical/global/` (or `canonical/projects/<id>/` with `--scope project:<id>`) → record provenance in `bindings.yaml` → compile to the targets **of that scope**. `--mem-skill-id` optionally binds a Nowledge Mem skill at the same time.

```bash
collider adopt ~/.claude/skills/my-debug --dry-run
collider adopt ./team-skills/release-check --mem-skill-id skill_abc123
collider adopt ./crawler/rules/repo-conventions --scope project:crawler
```

The scope decides where things get written — not "write everywhere if possible". In config, `scopes.projects[].root` is the repo root, and project target `path`s are written as relative paths (`./AGENTS.md`, `./.cursor/rules`), **resolved against root, not the current working directory** — otherwise the same command run in another directory would write rules into that directory. Global skills only write global targets; project skills only write their own project's targets: cross-scope promotion is explicitly forbidden by the design contract (conclusions from `privacy_spaces` must not be promoted to global without redaction), so compilation pairs by `(skill, scope)`, not a Cartesian product over all targets. The `--scope` id becomes a directory name under `canonical/projects/`, so `/`, `\`, `.`, `..` in an `id` are errors at `collider doctor`/load time.

8. `collider status` — upstream lock versions, targets per scope (`Targets (N)` with each line tagged `global` / `project:<id>`), `bindings.yaml` row counts, and the health of every managed skill: which scope it belongs to, whether it is in sync with **that scope's** targets (how many files differ), and whether tokens exceed the 2500 budget. `Review ignores: N in force, M cooling down` is the state of the review ledger: ignores still in force mean that collision was repeatedly judged noise; cooling-down ones come back on their own. When the ledger can't be read it reports `unreadable` rather than showing 0 — painting a parse failure as "no ignores" would make people think the guardrail is on.

9. `collider mem probe` / `collider mem push [report]` — the Nowledge Mem MCP channel: `probe` only does `initialize`; `push` sends the report's `propose_skill_improvement` / `suggest_skill_check` into Mem. **The target skill_id comes only from `bindings.yaml`; ids written by the model in the report are never trusted**; unbound skills are skipped with a warning. Mem's own approval and A/B run independently; nothing is silently activated locally.

10. `collider trigger status` / `collider trigger install [--dir] [--force]` — the thin-trigger `SKILL.md`: it does exactly one thing — run `collider collide --session <this session>` for one deterministic collision, then hand review back to the terminal (a host agent reviewing its own proposals is "player and referee in one", so the trigger skill is explicitly forbidden from running `collider apply` / `collider adopt` / `collider rollback`). `init` will not install it for you; `trigger status` distinguishes `missing / current / stale`. It **never overwrites** a file edited by hand or written by an older release: the plain call refuses and names `--force` (which is what `stale` means). Replacing it silently would throw away the lines in it that belong to a human — every other write path here preserves hand edits.

11. `collider outcome` — did the applied guardrails actually help. `collider apply` writes every change into `state/outcomes.jsonl`; afterwards, whenever `collider collide` re-validates the same `(skill, collision_type)` in a thread **newer than the patch**, a recurrence is recorded (into `state/recurrences.jsonl`, also appearing in the report's `recurrences`). Only gatekeeper-accepted collisions count as evidence — model-hallucinated friction cannot convict a good guardrail; the thread the patch came from does not count as a recurrence.

```bash
collider outcome            # per guardrail: times applied / last applied / recurrence count and latest recurrence time
collider outcome --json
```

12. `collider eval` — re-run phase0's 50-case Golden set with this binary, checking the five exit red lines. Without `--live` each case answers with its own bundled `mock_stage1/mock_stage2`, measuring the pipeline rather than the model; `--live` switches to the gateway from the delivery config, verifying "does it still hold when the local/remote model is swapped". A live run takes ten-plus minutes, so progress is printed case-by-case as `[i/N] <case_id>` to stderr (suppressed under `--json` or redirection, to avoid polluting machine-readable output). The case set is compiled into the binary (`internal/golden/data/`); `--cases` can audit an updated set or run the 3 cases of the sixth collision type. **The Go pipeline must match phase0 case by case**: the test `TestEmbeddedSetMatchesPhase0` fails outright when the copy drifts from `phase0/evals/`.

`--fixed-stage1` replays each case's bundled stage-1 extraction while keeping later stages live; for a stage-2 prompt ablation this removes extractor variance and ensures a negative case's distractor cluster actually reaches stage 2. Every case in the JSON report carries `run_results`, preserving each sample's accepted/rejected counts, details, recall, usage and pass verdict. Each case and each sample also records raw stage-2 observability: `proposals` counts every collision stage 2 returned before the gatekeeper dropped any, `destructive_proposals` counts those whose patch ops remove existing rule text (`delete_block`, or a `replace_block` that shrinks its search text — the gatekeeper's own predicate), and `proposal_details` labels each as `skill / collision_type (confidence)` with a `[destructive]` marker. A low-confidence destructive proposal is rejected as a bare `below_confidence_threshold` (the gate weighs destructive corroboration only when no earlier reason fired), so these counters are the only place the raw destructiveness is visible. `rejected_details` labels carry the collision type and confidence too: `skill / collision_type (confidence): reasons`. Under `--repeat <n>`, the case-level `accepted` / `rejected` counts and detail labels aggregate every sample, and groundedness plus patch applicability are computed over every sample too, not only the final run. `--max-skill-tokens <n>` temporarily lowers the per-skill token budget used by the eval gatekeeper and stage-2 payload (0 keeps the pipeline default), exercising the structured budget input and gatekeeper behavior. `--stage1-prompt <file>` / `--stage2-prompt <file>` are the live prompt-ablation entry points: they replace the system prompt for this run only, without rewriting the embedded prompts or any skill file. Because mock replies never read the system prompt, either flag without `--live` is rejected with exit code 2 rather than producing evidence-shaped noise. An empty file is a valid control arm meaning "no system prompt"; in a `--json` report, `prompt_overrides` records each override's SHA-256 and byte count, never its local path. Live eval spends from the same run-wide allowance as `collide`: stage 1 and stage 2 share `max_tokens_per_run` / `max_remote_cost_usd`. The `--json` report records the effective `max_skill_tokens`, plus calls, input/output tokens, cost, retries/repairs and `cost_known` in top-level and per-case `usage`, so an ablation arm can be compared by quality and actual consumption.

```bash
collider eval                       # mock: 0.01s, all five red lines green
collider eval --live                                         # text report; per-case [i/N] to stderr in the terminal
collider eval --live --json > report.json                    # machine-readable report (progress silent with --json)
collider eval --case pos_01,pos_03                        # reproduce specific cases (locate model variance)
collider eval --live --repeat 3 --case pos_02             # run one case 3 times, all must pass (quantify gateway jitter)
collider eval --live --stage2-prompt variants/stage2-no-examples.md --repeat 3 --json \
  > ablation-stage2.json                                  # prompt ablation; the report records prompt sha256/bytes
collider eval --bucket preservation
collider eval --cases internal/golden/data/bloat_cases.json   # the 3 cases of the sixth collision type
```

12b. `collider audit` — rule auditing (read-only for skills, append-only for the verdict ledger): `collider collide` answers "where did things go wrong"; `collider audit` answers the inverse — **are the existing rules doing anything**. It extracts every bullet rule from local skills and adjudicates each against real sessions from the last N days: `compliant` (applicable and followed) / `violated` (applicable and violated) / `unobserved` (never touched). Verdicts must carry verbatim evidence; a verdict whose evidence is not in the cited thread is demoted to `unverified` rather than trusted — the same anti-confabulation discipline as the collision pipeline. Lookup-table reference bullets (color values, font names, version numbers, parameter tables) are not adjudicable — they can only be used or unused, never reported as `violated`/`compliant`. One LLM call per thread (`routing.collision_engine`), privacy spaces remain fail-closed, egress text still passes L1/L2. It consumes no watermarks and never rewrites a skill: it is measurement, not intervention. Every run appends its verdicts to the local audit ledger `state/audit_verdicts.jsonl` (keyed by a hash of the normalized rule text — an edit intentionally breaks the chain; corrupt lines fail closed, because shortening the observation history by mistake would amplify pruning power). `violated` rules lead the report with evidence.

The `unobserved` long tail is not a dead end but evidence: a rule that is neither followed nor violated across **≥2 independent audit runs spanning ≥7 days** (one compliant/violated verdict disqualifies it — a rule that fired is not dead weight) is injected into the collision pipeline's Stage 2 payload as `unobserved_rules` (only while the rule text is still present in the skill body, so stale entries cannot mislead) and becomes a legitimate evidence basis for `rule_bloat_prune` — the ledger is itself multi-sample evidence and satisfies the corroboration floor. Two honesty constraints ride on the prompt and human review: the rationale must truthfully say "dead weight dilutes the attention budget", never invented harm (a rule that never fired cannot have caused any); and **protective rules** — disaster red-lines around data deletion, production, credentials, money — may never be pruned on unobserved evidence alone, because their never firing is what working looks like.

```bash
collider audit                          # last 7 days, all skills
collider audit --skill systematic-debugging --days 30
collider audit --project ~/code/go-crawler --json > audit.json
```

13. `collider export [--target rulesync] [--dir .rulesync]` — export canonical skills as a `rulesync` source directory (`skills/<name>/SKILL.md` + companion files, frontmatter `targets: ["*"]`), leaving long-tail formats to `rulesync generate`. Measured: after export, `rulesync generate` wrote `.claude/skills/`, `.agents/skills/`, `.opencode/skills/` — three targets, `references/` carried along, `rulesync doctor` zero warnings. Exported files are 0644 project files, not secrets, so they don't go through 0600. Export reads all canonical scopes, and because two same-named skills would overwrite each other in the flat layout, name collisions are refused with both scopes named. Every skill passes the compiler's own check first (`compile.ValidateFrontmatter`): a non-conforming name, a missing or over-long description, or a `compatibility` over 500 is refused with a pointer to `collider status` — the export is somebody else's input, and writing a file the specification rejects hands that error to a reader who cannot report back.

14. `collider ignore [skill:collision_type]` — make review conclusions stick. In the review screen, `s` (skip this time, 14-day cooldown) / `i` (don't bring this up again) write into `state/review.jsonl`; `collider collide` now reads this ledger and suppresses the same friction already rejected, while still listing it in the report's `suppressed_by_review` and noting it on stderr — silent absence would be misread as "a clean round". `--all` only re-reads traces; it does not override human decisions; undoing requires an explicit `--remove`.

`i` is not a one-key decision: it first asks for **scope**: `[1]` global permanent, `[2]` this project only (if Stage 1 didn't identify a project, this option automatically degrades to global — otherwise it would write an entry covering nothing), `[3]` global but re-alert once the upstream text changes (unavailable when there's no cached baseline). After the scope, you may type one line of rationale. The three scopes key differently: global decisions cover all projects, project decisions cover only their own path, project-less collisions are never covered by project decisions — when you can't prove it's the same one, ask again. Until-upstream-change decisions store the hash of the upstream text at the time; after `collider sync` changes the text, the proposal automatically resurfaces; when comparison is impossible (missing hash), the default is to remind.

```bash
collider ignore --list                                  # three columns: DECISION / SKILL:TYPE / SCOPE, global first
collider ignore my-debug:missing_guardrail --reason "already in CLAUDE.md"
collider ignore my-debug:missing_guardrail --project /work/alpha --reason "this repo has its own rules"
collider ignore my-debug:missing_guardrail --until-upstream-change --reason "waiting for upstream"
collider ignore my-debug:missing_guardrail --project /work/alpha --remove
```

15. `collider history [skill]` / `collider rollback <skill|stamp>` — review apply records and collision runs. Given a stamp, replay that run's `manifest.json` in reverse: overwritten files restored byte-for-byte, created files deleted (skipped with a note if hand-modified since).

16. `collider patrol` — one execution of guardian scheduling: `sync` → `collide` → audit rotation → **one desktop notification only when there are validated collisions or recurrences**, never `apply`. **Rotation audit** (`--audit-count`, default 3, 0 disables): every patrol audits the N least-recently-audited skills, so the verdict ledger thickens on a predictable cadence instead of only when someone remembers — the ledger itself is the rotation state (no rows means never audited, so those go first; ties break alphabetically), with no new state file to drift. A quiet collide does not skip the rotation: audit consumes no watermarks, and absence across weeks is exactly what deadweight evidence is made of; a truly sessionless window records nothing, honestly (no work happened, so nothing was learned), and stops the remaining rotation rather than paying for identical empty-window calls per skill. One skill's audit failure warns without failing the patrol. This is the entire implementation of "disturb only for high value": nothing new (all watermarks hit) is the normal hourly outcome — no notification, no failure; `--dry-run` ends before any request is sent, so it never notifies either; a notification that fails to send only writes one `warn` line and prints the result path — the findings are already on disk, so a notification failure must not fail the patrol. **A sync failure no longer aborts the patrol**: the watermark, not the sync, is what prevents re-colliding the same threads, so a transient network failure degrades to a warning and the patrol collides against the snapshots on disk — a week collided stale beats a week not collided at all. The degradation is loud: the notification discloses the staleness, and even a quiet week posts one "patrol needs attention" notification when the sync failed, because a sync that fails every week is exactly the infrastructure rot an unattended system must surface. The same notification fires when the collide step itself hard-fails — a patrol that only announces findings would otherwise die silently for weeks.

```bash
collider patrol                     # sync + collide + rotation audit + notify
collider patrol --audit-count 5     # audit two more skills per week (cost for ledger depth)
collider patrol --audit-count 0     # disable the rotation, collide only
collider patrol --no-sync           # run once with the snapshots on hand
collider patrol --dry-run           # cost estimate only, no requests, no notification
collider patrol --no-notify         # run, but don't pop a window (debug/CI)
collider patrol --json              # machine-readable (for schedulers scraping output)
```

16b. `collider ui` — the native desktop evidence window. It replays `state/trials.jsonl` and `state/audit_verdicts.jsonl`: overview, signal panel, trial-rule master-detail, per-rule verdict timelines and the verdict log. The signal panel also read-only scans the newest 30 `reports/collide-*.json` files to summarize tokens, cost, verified collisions, recurrences and runs meeting the notification bar; reports now carry `usage.cost_known`, so an unpriced remote gateway — or one that omits metered usage — is shown as unknown cost rather than misleading zero dollars, and a mixed window shows the priced dollar total only as a lower bound. The window is read-only over evidence ledgers; the one file it owns is its appearance preference, `state/ui_prefs.json` (Obsidian / Paper blue / Paper orange). Rule details keep the full copy while list rows use the truncated summary; the verdict page filters by compliant / violated / unobserved and by project.

16c. `collider mcp` — a stdio MCP server (newline-delimited JSON-RPC). **Dual-era**: a modern client (`2026-07-28` and later) has no handshake — every request declares its revision in `_meta["io.modelcontextprotocol/protocolVersion"]` and is answered directly; a revision this server does not implement is refused with `-32022` and the list it does support, never answered in an older revision (the specification forbids that silent downgrade). The legacy `initialize` handshake still works (`2025-06-18` / `2025-03-26` / `2024-11-05`). Its default surface is read-only: `install_health` returns the same diagnosis document `collider doctor --json` prints (one `collectChecks`, so the diagnosis an agent reads cannot drift from the one a human reads); `patrol_status` reads patrol success bookkeeping, report inventory, rotation visits and the newest report summary; `trial_rules` reads probation rules with compliant / violated / unobserved evidence counts; `verdicts_query` filters verdict rows by verdict, skill, project and rule_hash (newest first, default 100, capped at 500); `signal_summary` reads the same aggregates as the native signal panel: patrol cost/value, trial funnel, verdict trend and skill hotspots. `promote_rule` / `rollback_rule` reuse the same write path as `trial resolve`, but every call requires a human to type `yes` on the controlling terminal; without `/dev/tty`, or with any other answer, the write is refused — the agent cannot authorize itself.

17. `collider schedule install|status|remove` — put `collider patrol` on a timer. macOS writes `~/Library/LaunchAgents/com.memory-collider.patrol.plist` and runs `launchctl load -w` (launchd scans only this one directory at login; writing under the Memory Collider home would mean running once and disappearing); Windows first writes a wrapper script at `<home>/patrol.cmd` then registers with `schtasks /create /tn MemoryColliderPatrol` (`/tr` accepts a single command line reparsed by Windows' own quoting rules, so paths with spaces would split into two arguments — hence argv goes in a .cmd; `cd /d "%~dp0"` because scheduled tasks start from `system32`; logs append to `patrol.log`); Linux prints one `crontab` line rather than rewriting the user's crontab. `ProgramArguments` are all absolute paths — the scheduler's `PATH` is not your shell's. `--hour` must be 0-23, `--interval` daily or weekly, and `--days` at least 1: all three land in an unattended timer, and an out-of-range value should not wait for the first firing to be noticed. `schedule status` compares the installed artifact against the flags this release would write: a timer carrying a flag the current `install` no longer emits (an older release's `--throttle-hours`, say) is reported `stale` with the command to refresh — an artifact outlives the binary that wrote it, and a rendered plist cannot show which flag nobody writes any more.

```bash
collider schedule install --interval weekly --hour 9
collider schedule status            # loaded or not, next run, log size
collider schedule install --dry-run # print the plist, don't write or load
collider schedule remove
```

Measured: `plutil -lint` passes, `launchctl list com.memory-collider.patrol` shows the label, and after `remove` both label and file are gone.

18. `collider contribute [report] [--id col_001]` — the reverse PR of team-collaboration mode: turn one **validated** collision into a patch you can send to the upstream repo. The PR body carries only the abstract root cause (friction category, tech stack, occurrence count, tool failure count) and the rule itself; evidence excerpts, `thread_id`, project names, `space_id` **never appear** — and the generator does not scrub after the fact: if any of those remains in the finished artifact, the whole contribution is **refused** (`the contribution still carries …; a team PR carries the rule, never the session`). The patch is a real unified diff: generated only when the base on disk still matches the report's recorded `base_hash` (otherwise it falls back to a "summary diff" explicitly marked as not directly applicable in the body); `git apply SKILL.patch` verified working.

```bash
collider contribute                                       # one patch per accepted collision in the latest report
collider contribute --id col_001 --repo git@example.com:team/skills.git
collider contribute --dry-run                             # print the PR body only, write nothing
```

Output is 0644 (a public artifact meant for a repo, not a secret): `<home>/contributions/<stamp>/<skill>/SKILL.patch` and `PULL_REQUEST.md`.

19. `collider contribute --pr <checkout>` — turn one reviewed collision directly into a commit in the upstream repo: branch `memory-collider/<skill>`, the commit contains only that `SKILL.md`'s new text, and the `gh pr create` argv is printed first before deciding whether to execute.

```bash
collider contribute latest --id col_001 --pr ~/src/acme-skills            # commit and print the gh command
collider contribute latest --id col_001 --pr ~/src/acme-skills --open     # commit and actually open the PR (a public act)
collider contribute latest --id col_001 --pr ~/src/acme-skills --branch wip/x --base dev --json
```

Four decisions: the branch is always created fresh on `--base`, never on the current HEAD ("start from where you are" would drag unrelated commits into a public PR; measured on a checkout carrying `feature/other`, the history contained only `dev base` + this commit); if the base isn't found, error rather than falling back to HEAD; `--open` is explicitly off by default — a PR is a public act on someone else's repo; the commit happens before any output, `--json` included, with `pull_request` embedded in the JSON — otherwise someone passing `--json` would produce artifacts without committing.

20. `collider team pull|status` — the org pins its upstream manifest in its own repo (`.memory-collider/upstreams.yaml`); after a member runs `collider team pull`, it is written into `config.yaml`'s `upstreams` and recorded in `state/team-manifest.yaml` (0600) along with the commit. With `team.enforce: true`, **every command** refuses to run (exit 2) when `upstreams` diverges from the pulled manifest, pointing out which field was changed and how to get back.

```bash
collider team pull --repo git@example.com:acme/skills.git          # accept the org manifest
collider team pull --dry-run --json                               # only see what would change
collider team status                                             # pulled version / drifted fields
```

The check lives in `loadConfig`, not in any single command: a newly added command cannot forget it, and thus cannot quietly read a ruleset the team never approved. `collider team pull` itself goes through `loadConfigUnmanaged` — it is the command that pulls members back in line, so it must remain usable when the config has already drifted. `collider doctor` is likewise not blocked (otherwise nothing could diagnose the breakage), but it prints a `team` check line.

21. `collider projects list|confirm|forget` — FR-3 L3 first-run inspection of new projects. The first time any project directory appears, it must be confirmed once: `local` (conversations never leave this machine) or `remote` (may go to the remote gateway after redaction). The decision is based on **whether this run will actually egress**, not on what the config permits: with a local gateway, new projects are auto-recorded as `local` and the run continues (nothing can leak from a local run; blocking it would only make first runs on new machines impossible); when a remote gateway is involved, the same project aborts immediately and is named — because that is exactly the case the requirement defends against. `--dry-run` is also blocked (budgeting for a disallowed transmission is misleading); `--inspect-redaction` is the exception — it sends zero bytes, and what it reads is exactly "the evidence you should look at before confirming". Unattributed threads settle under a sentinel key: cursor's composer store records no working directory, so its threads have no project — yet their content still leaves the machine on remote runs. They are gated under `(unattributed threads)`, confirmed once like any named project; the confirmation honestly means "unattributed sessions may leave, masked", not that any particular project was vouched for. Attribution is never guessed from context fields — inferring a project would silently widen a privacy decision. **A project confirmed `local` no longer hard-aborts a remote run**: its threads are withheld before any egress (never watermarked, so a later local run still sees them), disclosed per project with counts in the report's `withheld_local_projects` — a silent absence would read as a quiet week. The audit (`collider audit`) passes the same gate: the judge is a remote-capable gateway too, and redaction is not attribution. A `--from-stage1` resume passes the same gate, and on that path it is the only one that can: a resume never re-reads the threads, so the gate has nothing but each cluster's own `project_hint`. A confirmed-local project's clusters are withheld before Stage 2 and disclosed per project with `clusters` counts (a silent absence would read as a quiet week); a cluster with no hint settles under the same sentinel instead of being exempt — otherwise a cluster could leave the machine having never been confirmed. The same predicate (`collide.SendableClusters`) prices `--dry-run`: a withheld cluster is not on the bill, and the notes say how many were dropped — an unexplained smaller number reads as a cheaper run rather than a quieter one.


22. `collider trial harvest|classify|add|status|resolve` — the probation lifecycle for rule candidates. The design premise: asking a human to predict whether a rule will help is an abdication — nobody can answer that in advance (evidence: the user's own 40 pending suggestions sat untouched for five days). The answerable question is what a trial costs. `harvest` pulls candidates from Nowledge Mem preference/procedure/learning memories over the local MCP endpoint (local-only, no egress; skips candidates already in the ledger); `classify` grades them with the cheap extraction-tier gateway — `not_rule` is dropped (70% of pilot-corpus memories were not rules at all), `autonomy` (removing human checkpoints, authorizing side effects) stays behind the human gate forever, `additive` (constraints whose worst case is friction) becomes trial-eligible, and uncertainty always resolves to autonomy. The classification payload passes L1/L2 redaction before egress. `adopt` infers ownership (explicit path in the text or longest project-directory match, scratch dirs blacklisted, honestly listing what it cannot place) and writes additive rules **distilled to single-line imperatives** into the trial section nested in the project's AGENTS.md memory-collider-rules block — distillation is not cosmetic: audit extraction reads single-line bullets, so an undistilled multi-line memory would measure as a truncated fragment whose hash never joins the trial ledger; `add` writes an additive rule into a skill's trial section (`collider-trial` markers) — **probation needs no measurement machinery of its own**: once in the skill, the rule is an ordinary bullet the existing audit pipeline measures. `status` cross-references the audit verdict ledger by rule hash. `resolve` promotes or rolls back on evidence. **Unified patrol rotation**: projects and skills share one least-recently-audited pool (trial rules live in project blocks; a skills-only sweep would starve probation evidence forever). **Patrol auto-resolve**: every patrol reads the ledger after the audit rotation and applies asymmetric thresholds — one violated verdict with verbatim evidence ends the trial (violation evidence is expensive to fake; once is enough), while promotion must be slow: at least 2 independent audit runs spanning 7+ days with zero violations. Actions trigger one notification — the human audits outcomes, never predictions. The lifecycle ledger `state/trials.jsonl` is append-only; a rule's current state is the latest row for its hash.

### Supplemental flag and subcommand index

This index spells out the command surface completely; the detailed behavior still lives in the command sections above. It exists so the README's “all flags” claim is enforceable by a test, not so every flag repeats its long-form semantics.

- Global: `--home` selects the Memory Collider home (default `~/.memory-collider`), including state, reports, snapshots, UI preferences and the ledgers MCP reads.
- `collider init` / `collider adopt`: `--force` permits overwriting an existing config or canonical copy; without it, overwriting operations must refuse.
- `collider adopt`: `--name` overrides the canonical skill name (the frontmatter `name` is the default); `--normalize-metadata` flattens non-string YAML values inside `metadata` into Agent Skills spec-compliant dotted string entries in the adopted canonical copy without modifying `cache/bases/`. Cached upstream benchmarks can be adopted by shorthand `<upstream>/<skill>` (or a unique cached `<skill>` name) as well as by path.
- `collider status`: `--activation-budget` additionally measures description and when_to_use sizes against the activation budget.
- `collider sync`: `--diff` prints only upstream additions/changes/removals rather than every skill.
- `collider collide` / `collider patrol`: `--limit` caps threads read per source; `--max-traces` caps selected threads replayed into the model; `--replay` controls messages replayed per selected thread. `collider collide --thread` audits one thread id and reads only the adapter that can hold it.
- `collider apply`: `--report` selects the report JSON (newest by default); `--format` is the `text` / `json` compatibility spelling (new scripts should prefer `--json`); `--rule-target` explicitly names the AGENTS.md/CLAUDE.md-style rules file when a `new_rule` proposal cannot infer one.
- `collider mem push`: `--report` selects the collision report JSON to push (newest by default).
- `collider rollback`: `--stamp` restores a specific history stamp instead of the newest backup for the skill. The argument may be either shape: a value that looks like a stamp (`20261206T090000Z`) with no manifest behind it is answered with "no rollback point" and a pointer at `collider history`, instead of searching the backup list for a skill of that name.
- `collider ignore`: `--category` records the closed rejection class (wrong-evidence / already-covered / too-narrow / too-broad / disagree).
- `collider eval`: `--bloat` replays the embedded rule_bloat_prune set instead (mutually exclusive with `--cases`); `--value` runs the v0.6 value-quality benchmark suite (cross-project synthesis purity, zero-error workflow retro, anti-fluff negative controls, and subgraph diff accuracy; supports `--live`); `--catalog` selects the skill catalog; `--limit` runs only the first N cases.
- `collider audit`: `--judge` uses a named judge gateway and records that provenance; `--limit` caps adjudicated threads (one call per thread); `--no-relevance-filter` bypasses the lexical relevance pre-filter; `--projects` scans every project carrying memory-collider rules.
- `collider patrol`: `--health` runs only the budget/duplicate-rule health pass; `--throttle-hours` skips when the last successful patrol is younger than N hours (useful for “fire daily, introspect weekly” schedules).
- `collider team pull`: `--manifest` selects the manifest path inside the organization repository; `--ref` selects a branch, tag or commit.
- `collider projects confirm`: `--privacy` records the `local` / `remote` privacy level; `--note` records why a human chose it.
- `collider trial classify`: `--input` names the candidate JSONL. `collider trial harvest`: `--out` selects the candidate JSONL output (stdout by default), and `--limit-per-type` caps memories read per type. `collider trial adopt`: `--global` adopts unclaimed proposals into the global user-preferences channel. `collider trial resolve`: `--promote` / `--rollback` explicitly promote or roll back one rule hash.
- Expanded spellings of compactly written subcommands: `collider projects confirm`, `collider projects forget`, `collider trial classify`, `collider trial add`, `collider trial status`, `collider trial resolve`, `collider trial adopt`.

## The four-target compilation contract

| Target | Write location | Rules |
|---|---|---|
| `claude_code` / `agents_standard` | `<path>/<name>/SKILL.md` + `references/` | validate frontmatter against the [Agent Skills specification](https://agentskills.io/specification): `name` lowercase letters/digits/hyphens with no leading or trailing hyphen, ≤64; `description` required, ≤1024; `compatibility` ≤500; `metadata` a map of string to string. External symlinks skipped by default, never write into someone else's package cache |
| `agents_md` / `CLAUDE.md` | `<path>` | only modify inside `<!-- memory-collider:begin id="..." hash="..." -->` fences; default `guardrails_summary` ≤300 tokens, over-budget truncated by line with a note that the full text is in `canonical/` |
| `cursor` | `<path>/<name>.mdc` | enforce `description` / `globs` / `alwaysApply: false` / `managed_by: memory-collider`; files without that marker are never touched |
| `nowledge_mem_mcp` | `http://127.0.0.1:14242/mcp` | bound `skill_id` → `propose_skill_improvement` + `suggest_skill_check`; new skill → `create_skill`. Everything goes through Mem approval |

Handwritten content outside the fences is always preserved byte-for-byte; recompiling the same fence is idempotent (identical content means `skip`).

Validation refuses only what the specification forbids: consecutive hyphens (`my--skill`) are legal, and optional fields the specification leaves open (`license`, `allowed-tools`) are copied byte for byte, never parsed or rewritten. `metadata` and `compatibility` are parsed solely to enforce their bounds; the compiled file is still the original bytes.

An upstream skill can break the specification itself: `anthropic-skills` ships `claude-api` with a parsed `description` of 1068 characters against the 1024 cap (a folded YAML scalar, so measuring the line tells you nothing). Compilation is refused and `collider doctor` names the file and the overrun. This tool does not rewrite upstream bytes — trimming the upstream body to make it compile would publish a local copy that differs from upstream, and the next `sync` would overturn it. The fix belongs upstream: subscribe to a repaired version, or `collider adopt` a local copy if you want the skill anyway, after which it is yours to maintain (`doctor` then checks it under `canonical/`).

`agents_md` / `CLAUDE.md` is a fenced block, not a skill directory: only `name` and `description` reach the fence, while `allowed-tools`, `license`, `metadata` and `compatibility` have nowhere to live in it. When those fields have to travel with the file, compile to `claude_code` / `agents_standard` — that is the shape of the target, not a lost field.


## Key invariants

- Config never stores plaintext secrets: a remote gateway's `api_key` must be `${ENV_VAR}`, expanded in memory only.
- Content between `<!-- memory-collider:preserve:start/end -->` is a forbidden zone: a patch hitting a preserve zone, or inserting a new block into a section containing one, is always refused.
- Patches use only structured operations (`append_to_section` / `prepend_to_section` / `insert_section_after` / `replace_block` / `update_frontmatter` / `create_file` / `delete_block`), never line-number diffs; `old_text` must match verbatim.
- Re-proposing the same rule is refused; repeated runs do not bloat the skill.
- An unreachable upstream affects only that subscription, the rest proceed; `--dry-run` walks the whole pipeline without writing target files or modifying skills.
- When the same session is recorded by both Nowledge Mem and Claude Code logs, merge by Session UUID: keep Mem's Space metadata, adopt the local JSONL's real `is_error`; the merge result goes into the report's `dedupe`.
- Budgets are hard gates: `max_tokens_per_run` / `max_remote_cost_usd` are accounted before any request is sent — over budget means abort, not error-after-the-fact; the cost gate applies only to non-local gateways. A remote gateway with `max_remote_cost_usd` enabled must define `pricing_per_1m`; missing pricing is not treated as zero cost, it fails closed before the call. `max_remote_cost_usd: 0` is the explicit token-only operating mode.
- An empty `privacy_spaces` list is a valid single-space mode: it means no additional named space is locked local, while the project-level first-seen local/remote gate still applies. Add spaces here only when Nowledge Mem or trace adapters really use several spaces and some of them must never leave the machine.
- `collider init` writes nothing to host directories; only `collider trigger install` / `collider apply` / `collider adopt` land in places like `~/.claude/skills`.
- Runtime logs contain no conversation text or request bodies; only explicit `--debug-unsafe` dumps (redacted) request bodies to stderr, preceded by a warning line.
- Nowledge Mem's `thread_search` ignores `offset` (measured: offset 0 and 50 return the same page of 50), so pagination must dedupe by `thread_id` and stop when no new entries appear, or patrol loops forever.
- `rule_bloat_prune` is the sixth collision type (v0.2): the precondition is **the local text already has the rule, merely drowned in redundancy/contradiction**, and the patch must contain at least one operation that actually shrinks the text (`delete_block` or a shorter `replace_block`), otherwise the gate drops the whole thing as `bloat_without_prune_op` — "slimming" that only adds makes the ruleset grow forever, which is exactly what this type exists to prevent.
- One write leaves one stamp: the changes, backups, and `manifest.json` for `canonical/` and all targets are recorded in a single transaction. Early versions took one stamp for `apply` and another for `installSkills`, so `collider rollback <stamp>` could only restore half — and the half left on disk was the modified half.
- State and target files are always written atomically: same-directory temp file → `fsync` → `chmod` → `rename` (rename across filesystems is not atomic, so the temp file must be created beside the target). Writing commands (`apply` / `adopt` / `sync` / `rollback`) first take the `state/run.lock` singleton; if the holding process is dead, the wreckage is cleaned up before retrying; `--dry-run` takes no lock — it writes nothing, and a preview is most needed exactly when another run is still going.
- Target-side optimistic locking has two layers, each defending a different thing: the report's `base_hash` defends "modified after the report was generated", `state/written.json` defends "a file collider wrote last round was hand-edited since" (`was edited by hand since collider last wrote it`). The second layer applies only to full-file-overwrite targets; fence-block injection preserves every line outside the fence by definition, so saying "refuse" to it would only leave people unable to proceed.
- Companion files keep their execute bits with the skill: `AssetSet` remembers the source `mode`, so `scripts/check.sh` is still `0755` at the target; missing mode with a `shebang` or `.sh/.bash/.py/.command` falls back to `0755`. Executable files refuse compilation without `upstreams[].security.allow_scripts` (`scripts_require_explicit_approval`) — silently rewriting to `0644` would turn a runnable skill into readable but unrunnable text.
- A read error is not "file does not exist": `EACCES` and friends must become `refuse`, otherwise an unreadable `AGENTS.md` would be treated as an empty file and overwritten wholesale with a fence block.
- `--dry-run` is a preview of the same plan: it walks the same `stage` path but writes nothing, allocates no stamp, and doesn't write `state/written.json`; refused targets still appear in the plan, otherwise "not this time" would only be learned after a real run.
- If any target in a run is refused, exit code is 2: a partially successful run reporting ok would let scripts treat "didn't get written" as "already in effect".
- A report's `path` is not a trusted input: a non-`new_rule` patch must land inside `<home>/canonical/`, and anything else is refused by name. A report is a file — it can be edited or passed along — and `apply` is the one write path whose whole promise is "a verified patch you can trust".
- `collider rollback` follows the same rule: a file edited after the apply is **preserved** and named in a `skipped` line, and if anything was left behind the exit code is 2. What remains on disk is precisely what someone touched by hand; exiting 0 silently would let a script read "half rolled back" as "rolled back".
- A run that ends with exit code 0 and nothing done uses a different prefix: `NOTE:` marks the quiet outcomes (`nothing new`, `nothing to audit after privacy withholding`, a `--project` filter that kept nothing), and `ERROR:` belongs only to a non-zero status. A patrol that pages on the word ERROR in stderr would otherwise page on a quiet week.
- Before Stage 2, ask the ledger first: `Options.Suppressed` means globally ignored skills don't even get a request. Only global decisions may speak in pre-filtering — project decisions apply only after validation, when the project is known, otherwise one mistaken mute covers every repo at once.
- A citation must appear in the thread it claims: `citation_not_in_thread:<id>` is not a formality check — Stage 2 only receives the thread text of its own Space bucket, so quoting a neighboring bucket's conversation is out of bounds.
- A report is a pair of files: `reports/collide-<UTC>.json` and the same-named `.md`, derived from the same write, so a collision a human can read is always one `collider apply` can find; `.md` write failure only degrades (the JSON is the contract) and never turns a finished collision run into an error.
- `patched` in a report may be empty; `patch_ops` is the contract: when text is missing, `collider apply` replays the ops against the current bytes on disk; if the ops can't land either, it **refuses the write and leaves the original file untouched** — an early version wrote the empty string to disk, zeroing the skill content.
- The first-level keys of patch operations are exactly the keys in the prompt: `file` / `section_heading` / `after_heading` / `heading` / `search` / `replace` / `updates`. If the Go structs were changed to `path`/`section`/`old_text`, every compliant model reply would decode into empty operations and be recorded by the gatekeeper as `patch_apply_failed` — an entire patch set lost to one spelling, which is exactly what the 2026-11-26 Golden review caught.
- `state/outcomes.jsonl`'s `at` must be RFC3339: `history/<stamp>` is a directory name (`20261126T071454Z`), and comparing it against conversation timestamps always fails, so recurrences would never be detected.
- The review ledger is append-only, never rewritten: the "current" decision for any identity is always the newest entry, so `--remove` appends an `accepted` rather than rewriting the file; `ignored` never expires, `skipped` defaults to a 14-day cooldown.
- Review-ledger identities are scoped: global is `skill:type`, project is `skill:type@project:<path>` (paths preserved as-is — two directories differing only in case are two projects). Global decisions cover all projects, project decisions cover only their own, **project-less collisions are not covered by project decisions** — when you can't prove it's the same one, ask again. `i` in the review screen must pick a scope before landing in the ledger, because "don't bring this up again" and "don't bring this up in this repo" are two different promises.
- Scope and expiry are ledger fields, not prose: `scope` / `project` / `until` / `upstream_hash` absent means "an old global permanent decision", so old ledgers keep working unchanged. Until-upstream-change decisions store the hash of the upstream text; when comparison is impossible (either side empty), the default is to remind.
- `--filter` keys are a closed set and misspellings are errors: silently ignoring a mistyped key turns a CI filter from "only pass high-severity" into "pass everything", and the two runs' output looks identical.
- Both dual-source adapters are read: `--days` pulls both Nowledge Mem and Claude Code JSONL; the model side reads only each thread's newest `--trace-window` messages, because real friction concentrates at the tail and the first page of a long thread is pleasantries.
- Consumed threads are recorded in `state/watermarks.json`: the same batch of old conversations is not re-extracted as `--days` slides; `--all` re-reads.
- `local_sources.*.enabled: false` must actually stop reading: disabling Nowledge Mem in config yet still querying it is a privacy promise a user cannot verify in their own config file.
- Patrol disturbs people only when **validated** collisions or recurrences appear; `patrol` never writes target files and never fails because a notification failed.
- The launchd timer only recognizes `~/Library/LaunchAgents`, unrelated to the Memory Collider home; `ProgramArguments` must be absolute paths.
- The single command line of `schtasks /tr` gets reparsed, so the Windows scheduled task points at `patrol.cmd` rather than directly at the binary; `%` expands in .cmd even when quoted, so it must be written `%%`.
- `--json` is a contract, not a switch: when set, stdout carries exactly one JSON document (`writeJSON` is the only exit), progress and warnings go to stderr, and empty results still produce a document (`[]` rather than `null`, rather than a sentence like "nothing to push"). Two real incidents: `collider patrol --json` mixed `collider sync`'s progress table into the document; `collider mem push --json` printed only a sentence when the plan was empty, so on exactly those runs `| jq` received prose.
- `collider apply --json` outputs an `outcomes: []` document in both "no applicable collisions" and "`--filter` matched nothing" cases (the latter with an `error` field) and returns exit code 2: scripts must not receive a different shape of output just because the report happened to be empty that day.
- The review screen has three ways out: `[s]` save and quit, `[d]` discard and quit (`collider apply` then prints `review discarded: nothing was written and no decision was recorded` and returns 0), `[c]` go back and keep reviewing. `esc` and `q` are synonymous — making "the key that looks safest" the destructive one is a design error.
- Unviewed entries are `pending`, not `skipped`: recording `Pending` as skipped mutes them for 14 days on behalf of someone who never read them.
- `mode: propose_only` sends only proposals, never `suggest_skill_check`: checks are a different kind of object in Mem with a different review path; crossing this setting does what the config forbids. The binding table is queried by scope (`global` / `project:<id>`); a project skill that can't find its own row is treated as "Mem doesn't know it yet" and `create_skill` repeats.
- Terminal width is display width (`mattn/go-runewidth`): CJK occupies two cells, wrapping by rune misaligns the two panes; `wrap` greedily breaks on spaces first, hard-breaking only over-wide tokens (whole Chinese sentences, long paths) without truncating content. Below 68 columns the list is forced into compact rows.
- The org manifest passes config-level upstream validation at `team.Parse` (git needs url, local_dir/okf need path, type must be one of the four): the manifest lands verbatim in `config.yaml`, and config is validated on every load — a bad manifest would lock members out of `collider team pull`, the one command that can fix it.
- Windows notifications go through PowerShell + WinRT ToastNotification (`-NoProfile -NonInteractive -WindowStyle Hidden`); title and body are escaped as **PowerShell single-quoted literals** (`'` doubled, U+2018–U+201B folded to ASCII `'`), XML via `CreateTextNode`. Replacing only `& < >` neither escapes `'` injection (`'; calc; '#` closes the string) nor avoids a popup displaying `&amp;`.
- A team PR carries the rule, never the session: `collider contribute` **refuses** rather than scrubs when evidence excerpts/thread ids/project names/space ids remain; the patch is a truly applicable diff only while the base hash still matches.
- The team manifest has exactly one enforcement point: `loadConfig`. Block there once and every command is blocked; miss there once and every command leaks.
- Unknown fields, missing `name`/`type`, duplicate names, or version mismatch in the manifest are all refused: this is a contract shared by many people, and a typo must fail on the spot rather than make someone read one fewer upstream.
- Unified diff line counts must match git's: a trailing newline "ends the last line", it is not "one more empty line"; one line short makes `git apply` reject an otherwise correct patch.
- The first-run check for new projects judges "will this run actually egress", not "does config permit egress": a local run records the unknown project as `local` and continues, a remote run aborts and names it — both outcomes are written into `state/known_projects.json`, only the former needs to persist. A confirmed-local project is different from an unconfirmed one: the question is already answered, so a remote run withholds its threads with loud per-project disclosure instead of refusing to answer for every other project at once.
- A corrupt `state/known_projects.json` is an **error**, not an empty table: quietly forgetting all confirmations would re-egress a locally locked project right after an interrupted write.
- Project target `path`s resolve against `scopes.projects[].root`, not the process cwd: `./AGENTS.md` landing in the repo is the config's promise; landing in "whatever directory collider happened to run in" is a write nobody consented to. Relative paths in config are never rewritten (resolution is a view, not a rewrite), so the config file remains portable.
- Compilation pairs by `(skill, scope)`: global skills go only into global targets, project skills only into their own project's targets. Spreading global skills into every repo would make one `collider apply` write into every configured repo; putting project skills into global targets is exactly the cross-scope promotion the design contract forbids.
- A project `id` is a directory name under `canonical/projects/`, not free text: `/`, `\`, `.`, `..` are refused at config validation, otherwise a typo decides where files land.
- There is exactly one scope mapping: `canonical/<scope>` is decided by `skill.CanonicalDir` (`project:<id>` → `canonical/projects/<id>`), and adopt / apply / rollback / export all go through it. Two places each doing their own string concatenation yields `canonical/project:demo/`, a directory nothing can read.
- An empty `target_scope` means "no claim", not "claims global": old reports and old prompts don't write this field, and treating it as global would convict every one of cross-scope promotion and drop them wholesale.
- `--project` accepts only absolute-path `project_hint`s: Claude Code records cwd, opencode/Nowledge Mem record human-written titles, and titles never participate in matching — otherwise one "fix the crawler" pulls unrelated sessions into the project.
- The export layout is flat (`<dir>/skills/<name>/`), so same-named skills in two scopes would overwrite each other: name collisions are refused with both scopes named, rather than letting whichever wrote last silently win.
- **The three states of `symlink_policy`**: `skip_with_warning` (default, external symlinks never touched), `follow_canonical` (only when the link points into your own `canonical/`, in which case the other side is the source), `copy_detach` (drop the link and write your own copy). Unknown values are config errors, not silent defaults — this field decides whether writing passes through a link into someone else's directory; the write side `os.Remove`s the link first and never writes through it.
- **Recurrences change Stage 2's answer**: "the same friction reappeared after the patch" from `state/recurrences.jsonl` is folded per skill into `recurred_after_fix` injected into the payload; skills carrying this key may not propose another "add a rule" of the same type — they must touch load timing (`description`/`globs`) or provide a script, and if they can't write down "why it didn't stop it last time" they return empty.
- **`outcomes.jsonl` records `scope` and `friction_category`**: the former distinguishes "effective globally, ineffective in one repo", the latter says which category of friction was missed.
- **The two prompt sets are one contract**: `internal/collide/prompts/` and `phase0/prompts/` must be byte-identical (pinned by `TestPromptsMatchThePhase0Copy`); prompts describe semantics only and never name either side's payload keys.
- **`references/*.md` may be created, never replaced**: `create_file` is the only primitive valid for companion documents, the path must be `references/<name>.md`; an existing same-named file is refused (`companion_file_exists`), because `create_file` means create. `scripts/` never goes through patches — that is the compile-time approval gate's territory.
- **`## Local Overrides` is the second spelling of a preserve zone**: equivalent to `<!-- memory-collider:preserve:start -->`; the whole section (heading included, subheadings included) is read-only; `## 本地覆盖`, case variations, and trailing colons all count.
- **Preserve zones only grow, never change**: a patch may add a new `## Local Overrides` section when none exists (that is declaring a new preserve zone), but existing blocks must remain byte-identical in place.
- **`scopes.projects[].spaces` is a privacy declaration, not a comment**: `collider collide --project` reads only Spaces declared by that scope and also listed in `local_sources.nowledge_mem.spaces`; declaring a Space the latter doesn't list is a hard error (reading zero threads would be misread as "this project has no friction"). `--space` still overrides the declaration.
- **`fallback_working_memory_path` really is read**: when Mem's `mcp_url` is empty, or the Space has no Working Memory that day, this file is read instead (default `~/ai-now/memory.md`). A missing file is normal and silent; an unreadable one warns.


## Working alongside magpie library (optional)

If you use [magpie](https://usemagpie.ai)'s library to distribute skills across agents, Memory Collider patches can target the library's canonical copies directly — magpie's router symlinks (`.skills/<name>` points into the library, verified) propagate them to every agent instantly:

```yaml
scopes:
  global:
    targets:
      - type: agents_standard
        path: "~/.config/magpie/library/skills"
```

Five operating constraints:

1. Patch only skills already registered in magpie's `library.json`; add new skills on the magpie side first
2. Never write `library.json` or any other magpie-private state — it is magpie's state machine and also carries plaintext tokens
3. After a patch lands magpie will treat the skill as locally edited and freeze its upstream auto-updates — expected: upstream coordination is now Memory Collider's three-way merge job
4. Agents fed by copy-mode distribution (e.g. claude-desktop) do not receive patches instantly; redistribute from magpie
5. If a patch silently vanishes (a manual unfreeze in magpie overwrites it), `collider patrol` detects the drift

