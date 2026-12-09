> **Archive Notice (2026-12-09):** This file preserves the original v0.5.21–v0.5.52 autonomous maintenance backlog and release log verbatim.
> It has been superseded by the v0.6 North Star reset in [`docs/ROADMAP.md`](../ROADMAP.md).
> See [`AGENTS.md`](../../AGENTS.md), [`docs/NORTH_STAR.md`](../NORTH_STAR.md), and [`docs/archive/v0.5-drift-audit.md`](v0.5-drift-audit.md) before starting new work.

---

# Roadmap and work backlog

This file is the operating record for the autonomous work loop: what is known,
what is next, and what "done" means. Every block below carries an acceptance
criterion that a test can fail.

- Last state: **v0.5.20**, 943 tests, worktree clean, `make check` green.
- Loop contract: pick the highest open item, implement, verify, ship a release,
  tick it here with the version that carried it. Never tick an item whose
  acceptance criterion was not actually measured.
- Overnight authority: `general.herdrSkipPermissions=true` so a turn cannot stall on
  an approval prompt nobody is awake to answer. **Revert it**
  (`alma config set general.herdrSkipPermissions false`) when the loop is done.

## Where the project stands

The pipeline, privacy gate, eval harness and release chain are in good shape:
the resume path's privacy gate is closed (0.5.12), the dry-run bill no longer
prices withheld clusters (0.5.13), a privacy decision cannot be discarded
silently (0.5.14), `doctor` reports each problem once (0.5.15), every `--json`
command has a contract case (0.5.16), the MCP surface is pinned (0.5.17), a
zero exit code reads as `NOTE:` not `ERROR:` (0.5.18), and `apply` finishes the
compile `status` blames it for (0.5.19, 0.5.20).

What is left is mostly **interoperability with the published Agent Skills
specification** and a handful of thin spots that no test covers yet.

## P0 — a spec-valid skill name is refused  ✅ shipped 0.5.21

**Finding.** The official Agent Skills specification (agentskills.io/specification)
constrains `name` to "Max 64 characters. Lowercase letters, numbers, and hyphens
only. Must not start or end with a hyphen." `internal/compile` uses
`^[a-z0-9]+(-[a-z0-9]+)*$`, which additionally forbids consecutive hyphens, so an
upstream skill called `my--skill` snapshots fine and then fails to compile with
"must be kebab-case" — a refusal of a name the ecosystem accepts.

**Acceptance.**
- `ValidateFrontmatter` accepts `my--skill` and still refuses `-foo`, `foo-`,
  `Foo`, `foo_bar`, and a 65-character name.
- A test names the specification text it implements, so the rule cannot drift
  back without arguing with the quote.

## P1 — MCP protocol version is pinned to a superseded revision  ✅ shipped 0.5.22

**Finding.** `collider mcp` always answers `protocolVersion: "2024-11-05"`. The
current specification is `2025-06-18`; clients that require a newer revision
either downgrade or refuse. MCP's lifecycle says the server answers with a
version it supports and the client decides whether to continue.

**Acceptance.**
- `initialize` echoes the client's requested version when it is one this server
  implements, and otherwise answers the newest version it implements.
- Supported set is explicit in code with a test that every advertised version is
  actually served, and that an unknown future request falls back rather than
  failing the handshake.

## P1 — the specification's other frontmatter bounds are unenforced  ✅ shipped 0.5.23

**Finding.** The spec caps `compatibility` at 500 characters and types `metadata`
as a map of string to string. Collider validates only `name` and `description`,
so it can compile a skill other clients will reject, and it will never tell the
author why.

**Acceptance.**
- Over-long `compatibility` and non-string `metadata` values are refused with a
  message that quotes the bound.
- Skills without those fields still compile (they are optional).

## P2 — documented gaps worth closing when the P-items are done  ✅ shipped 0.5.24

- `internal/appui` renders the native evidence window at 39.5% coverage; the pure
  helpers are untested. A wrong number in a status panel is a quiet lie.
  ✅ table tests for `trimTo`, `compactNumber`, `shortStamp`, `shortDay`,
  `actionLabel` — which found `trimTo` slicing **bytes** (a Chinese rule text was
  cut mid-rune) and `compactNumber` printing `1000.0k` for 999999.
- The reference manuals never cite the Agent Skills specification.
  ✅ both manuals link it in the compile contract and state the two bounds.
- `agents_md` targets carry only `name` + `description`; the other frontmatter
  fields cannot survive into a fenced block.
  ✅ stated in both manuals next to the compile contract.
- `cli` package coverage sits at ~66%. The untested remainder is mostly error
  paths in `schedule`, `team` and `mcp` — worth a pass only where a failure would
  be user-visible.

## P2 — catalog loaders drop an unparseable skill without a word  ✅ shipped 0.5.25

**Finding.** `skill.LoadBases` and the canonical loader `continue` on any `Parse`
error. A skill with a broken frontmatter (unclosed fence, non-string metadata)
therefore disappears from the catalog instead of being named, and the run reports
"skill recall returned nothing" — which reads as "no upstream skills" rather than
"one skill is malformed". Distinguishable errors must be distinguished.

**Acceptance.** A load error carries the path and the parse message into
`collider status` / `doctor`, or the loader returns the error and the caller
decides; whichever is chosen, a test shows the bad skill is named rather than
silently absent.

**Shipped as a doctor check** (`checkSkillFiles`), because a loader has no writer
to warn on. On this machine it immediately named a real one: the upstream
`anthropic-skills` package ships `claude-api` with a 1068-character description,
over the 1024 limit — a skill `apply` would have refused with no explanation of
why it was never compiled.

## P0 — doctor never loaded the files every command depends on  ✅ shipped 0.5.29

**Finding.** `doctor` reported `0 fail` on a home whose `redaction.yaml` contained a
regex that does not compile and whose `bindings.yaml` was corrupt. Both stop real
work: an uncompilable dictionary halts every masking command (the loader's own rule:
a dictionary that cannot be compiled is not a reason to mask less), and a corrupt
bindings table stops `adopt`. The diagnostic command passed while nothing could run.

**Acceptance.**
- an invalid dictionary is a `fail` row naming the pattern, and "no dictionary
  configured" stays `ok`
- a corrupt bindings table is a `fail` row naming the file
- doctor's summary stops saying `0 fail` on such a home, and a test asserts the
  loader itself fails on the same fixture (so the check cannot pass by accident)
- ✅ shipped 0.5.29

## P1 — doctor never parsed the ledgers half the commands read  ✅ shipped 0.5.30

**Finding.** Same shape as the previous doctor gap, one layer deeper: `outcome`
exits 2 on a corrupt `outcomes.jsonl`, `trial status` exits 1 on a corrupt verdict
ledger, and doctor reported `0 fail` on that same home. The bug class is "a state
file grew a reader and the diagnosis did not", and it had now produced four
separate defects.

**Acceptance.**
- one table-driven check parses every ledger and store a command reads; a corrupt
  one is a `fail` naming the store, a healthy home prints one `ok` line
- the test asserts the loaders themselves fail on the fixtures, then asserts doctor
  exits 2
- ✅ shipped 0.5.30

## P1 — the doctor gaps were a habit, not four accidents  ✅ shipped 0.5.31

**Finding.** Four defects shipped of one shape: a state file grew a reader and the
diagnosis did not follow (skills dropped silently, warnings printed twice,
`redaction.yaml`/`bindings.yaml` unloaded, ledgers unparsed). Each was fixed by
hand, which is how a fifth happens.

**Acceptance.**
- an enumerator walks every package outside `cli` and lists every
  `func X(home string) (T, error)` — the shape of a store loader — and the test
  fails when one is not covered by doctor's tables
- the enumerator is proven to see the tree (a floor on how many it finds) and to
  catch a new one: adding `watermark.LoadExtra` fails the test naming it
- ✅ shipped 0.5.31 — which also found a fifth real defect while wiring it: a corrupt
  team manifest reported the same "run `collider team pull`" warn as an absent one

## P0 — export shipped skills the compiler refused  ✅ shipped 0.5.32

**Finding.** `collider status` printed `invalid: name "Bad_Name" ...` and `apply`
refused to compile it, but `collider export` wrote that skill into the rulesync tree
and exited 0. `export` validated only that the name was a safe **directory** name.

The exported tree is somebody else's input — `rulesync`, then whatever harness reads
its output — so a file the specification rejects is an error delivered to a reader
that cannot report back. Second instance of the same shape as `adopt` bypassing the
`compatibility` bound: *a write path with its own weaker gate*.

**Acceptance.**
- `export` calls `compile.ValidateFrontmatter`, the gate the compiler uses
- non-conforming name, missing description, `compatibility > 500` are all refused,
  the message points at `collider status`, and nothing is written
- ✅ shipped 0.5.32

## P1 — "how much is pending" was computed twice  ✅ shipped 0.5.33

**Finding.** `collider status` counts the files a compile would write and tells the
reader to run `apply`; `apply` decides whether it has work by counting the same
thing — with a different rule (one counted a `refuse` row, the other did not). They
happened to agree today, and would part company the moment either changed its mind
about a plan action. Same shape as the five defects above: one decision, two
implementations.

**Acceptance.**
- `compile.PendingDrift` is the single predicate; `status` and `apply` both call it
- the rule is pinned by a unit test (a refusal and a skip are not pending work)
- an end-to-end test parses the number `status` **prints** and compares it with the
  rows `apply --dry-run` would write, so the user-facing claim is the one compared
- ✅ shipped 0.5.33

## P1 — doctor checked the target directory, not the skill in it  ✅ shipped 0.5.34

**Finding.** With a target directory that is an ordinary directory holding
`<dir>/<skill>` as a symlink into another package, `doctor` printed the target as
`ok` while `compile.Plan` skipped that skill. The diagnosis answered a different
question from the one the compile asks.

**Acceptance.**
- doctor lints the per-skill path for the two directory layouts
  (`claude_code`, `agents_standard`) and names the skill, the link target and the
  policy
- the test asserts the compile really does skip the fixture, then that doctor's rows
  contain a symlink row
- ✅ shipped 0.5.34

## P0 — a partial rollback exited 0  ✅ shipped 0.5.35

**Finding.** `collider rollback` preserves a file edited after the apply (correct — it
holds a hand edit) and then exited **0** with `0 restored, 2 removed`. The apply path
already refuses partial success for exactly this reason, in its own words: a partial
run reporting ok lets scripts treat "didn't get written" as "already in effect".
Rollback had the softer half of the same rule.

**Acceptance.**
- skipped files are counted, still preserved, still named
- any skip makes the rollback exit 2 with a message naming what was left behind
- a complete rollback still exits 0 (tested both ways)
- ✅ shipped 0.5.35

## P0 — trigger install overwrote a hand-edited file  ✅ shipped 0.5.36

**Finding.** `trigger status` said `stale … Install it with: collider trigger install
--force`, and plain `trigger install` replaced the file anyway — there was no `--force`
flag at all, and `Install` had no way to refuse. A hand edit in that file disappeared
silently, which is the one thing every other write path in this tool preserves.

**Acceptance.**
- `trigger install` gains `--force`; without it, an existing file that differs from the
  embedded copy is refused (exit 2) and left byte-identical
- `--force` replaces it; an identical file stays a no-op
- ✅ shipped 0.5.36

## P2 — `--help` printed a command where a value belongs  ✅ shipped 0.5.37

**Finding.** pflag treats the first word of a usage string as the flag's argument
name, so `--days` "trace window handed to `collider patrol`" rendered as:

```
--days collider patrol   trace window handed to …
```

A reader is shown a command to run where a number belongs. The usage string had been
copied from a flag that legitimately named the subcommand.

**Acceptance.**
- the usage reads as a value and `--help` prints `--days int … (default 7)`
- a package-wide test fails on any flag usage string containing a backtick, since
  every usage in this CLI describes a value
- ✅ shipped 0.5.37

## P2 — schedule accepted a trace window that cannot work  ✅ shipped 0.5.38

**Finding.** `schedule install` validated `--hour` and `--interval` and not `--days`,
so `--days 0` and `--days -3` installed a plist carrying `"0"`. The timer runs
unattended; a window nobody defined is a scheduler that reports a quiet week forever.

**Acceptance.**
- `--days` below 1 is refused with the bound in the message, like its neighbours
- the default window still installs
- ✅ shipped 0.5.38

## P2 — a missing stamp was answered as a missing skill  ✅ shipped 0.5.39

**Finding.** `collider rollback 20260101T000000Z` answered `no backup for skill
"20260101T000000Z" in <stamps>`: a value shaped like a stamp but with no manifest fell
through to the skill path, so the reader was told to look for a skill where a stamp
belongs.

**Acceptance.**
- a stamp-shaped argument with no manifest is answered as a missing rollback point and
  points at `collider history`
- a real skill name keeps its older answer (a different mistake, a different sentence)
- ✅ shipped 0.5.39

## P0 — apply wrote wherever the report said  ✅ shipped 0.5.40

**Finding.** `apply` took `item.Path` from the report verbatim. A report whose accepted
collision named `/tmp/victim.txt`, with a matching `base_hash`, was written — the file
was replaced with the report's `patched` text. Reports are files: they can be edited or
handed to a colleague, and `apply` is the one write path whose promise is "a verified
patch you can trust".

**Acceptance.**
- a non-`new_rule` patch must resolve inside `<home>/canonical/`; anything else is
  refused by name, the file is untouched, and the run exits 2
- the boundary itself is tested: sibling prefix (`canonical-evil`), traversal and an
  absolute path outside are all rejected
- ✅ shipped 0.5.40

## P1 — doctor could not be consumed by a script  ✅ shipped 0.5.26

**Finding.** Every other surface speaks `--json`; `doctor` printed a table. An agent
or a scheduler asking "is this install healthy" had to scrape padded columns, and
the padded columns move when a check name grows.

**Acceptance.**
- `doctor --json` emits one document `{home, checks:[{name,status,detail}], summary:{ok,warn,fail}}`
- a failing check still emits the document and still exits 2 (the broken day is the day a consumer must not get prose)
- the case is registered in the JSON contract test, which the cobra audit now enforces
- ✅ shipped 0.5.26

## P2 — an agent cannot ask for install health over MCP  ✅ shipped 0.5.27

**Finding.** The MCP surface exposes patrol, trials, verdicts and the two write
tools, but not the diagnosis. An agent that just wrote a rule cannot ask whether
the install is healthy — it would have to shell out, which is exactly what the MCP
endpoint exists to avoid.

**Acceptance.**
- a read-only `install_health` tool returns the same checks `doctor` reports, with
  the same statuses
  ✅ `collectChecks` is the one implementation; a test asserts the tool's document
  matches `doctor --json` check-for-check and summary-for-summary
- `TestMCPAdvertisedToolsAreExactlyTheDispatchedOnes` still holds (both lists move)
- the schema marks it `readOnlyHint: true`

## P2 — an upstream skill that breaks the spec has no route home  ✅ shipped 0.5.28

**Finding.** `doctor` now names upstream skills that break the specification (this
machine's `anthropic-skills/claude-api` has a 1068-character description against a
1024 limit), and `apply` refuses to compile them. Refusing is right — the file is
not portable — but the user is left with a skill they cannot use and no way to say
so upstream. `collider contribute` is the existing route for a patch; a
specification violation is a different kind of report (a trim, not a rule).

**Acceptance.** Either a documented one-liner that fixes the copy in `canonical/`
without hand-editing (and records it as a local override), or an explicit note in
the reference that the answer is upstream. Decide from evidence, not preference.

**Decision: the answer is upstream, and the reason is structural.** Trimming the
upstream body so it compiles would publish a local copy that differs from upstream,
and the next `sync` overturns it — the same argument the ledger makes against
editing a target by hand. Both manuals now say so, and name the two real routes
(subscribe to a repaired version, or `adopt` a local copy you then own).

## Research notes (2026-12-06)

- **Agent Skills is a standard now.** Anthropic published the format on
  2025-12-18; by March 2026 OpenAI, Microsoft, JetBrains, Cursor, Gemini CLI,
  Goose and 25+ others shipped compatible clients. Any skill this tool compiles
  must satisfy the published frontmatter rules, not our recollection of them.
  Source: [specification](https://agentskills.io/specification.md),
  [index](https://agentskills.io/llms.txt).
- **MCP lifecycle.** `initialize` negotiates a protocol version; the server
  answers with what it supports, the client decides. Version strings live in the
  specification, not in the server's defaults.
  Source: [lifecycle](https://modelcontextprotocol.io/specification/2025-06-18/basic/lifecycle.md).
- **Prior art, and where this tool differs.** `vercel-labs/skills` owns discovery
  and installation; `backpass` treats AGENTS.md as weights and transcripts as a
  loss signal; `skilldrift` files an issue per drifted skill; Driftproof tests
  skills against prompts. None of them own the *lifecycle*: subscribe upstream →
  compile to many targets → collide with real friction → gate → roll back. That
  is this project's claim, and the eval harness is what makes it auditable.

## P2 — the record lagged the releases  ✅ shipped 0.5.41

**Finding.** Twelve shipped blocks sat unticked: the version mark lived only in the PR
body, so the roadmap claimed work was outstanding that had shipped up to eleven
versions earlier. A progress report read off this file was wrong.

**Acceptance.**
- every `## P<n>` heading carries exactly one of `✅ shipped x.y.z` or `⏳ open`
- a test fails on a bare heading, so the record cannot drift from the releases again

## P0 — the MCP surface spoke one protocol era, and the wrong one  ✅ shipped 0.5.42

**Finding (2026-12-06 research round).** MCP is now **dual-era**. The current revision
is `2026-07-28`, a *modern* one: there is no negotiation handshake, every request
declares its revision in `_meta["io.modelcontextprotocol/protocolVersion"]`, and a
server that cannot speak it **MUST** answer `UnsupportedProtocolVersionError`
(`-32022`, `data: {supported, requested}`). Legacy is the `initialize` handshake,
`2025-11-25` and earlier.

`collider mcp` was legacy-only and **ignored `_meta`**: a modern request was answered in
an older revision, which is exactly the silent downgrade the specification forbids — the
client believes it is talking `2026-07-28` while the server behaves as `2025-06-18`.

**Acceptance.**
- a request declaring `2026-07-28` is served with no handshake
- a request declaring an unknown revision gets `-32022` with `supported` and
  `requested`, and no result
- a legacy client with no `_meta` keeps the handshake path unchanged
- both directions tested; reverse-verified by disabling the check
- ✅ shipped 0.5.42

## P1 — nothing forced a re-read of the external specifications  ✅ shipped 0.5.43

**Finding.** Two protocol revisions landed inside one working day: the Agent Skills spec
was read and implemented (0.5.21–0.5.23), then MCP turned out to have moved to a
`2026-07-28` "modern" era that the server did not speak (0.5.42). Both were found by
remembering to go and look, which is not a mechanism — this repo has already shipped
five defects of the shape "one decision, two implementations", and a research habit is
the same fragility with a friendlier name.

**Acceptance.**
- `docs/spec-versions.json` records the revisions this tool speaks, the source URL, and
  the date each was last read
- a test fails when the record disagrees with the code, and also when `verified_at` is
  older than the window — a stale record is the same failure as a wrong one
- `doctor` prints the revisions this binary speaks, so a connection refusal has an answer
- ✅ shipped 0.5.43

## P2 — an empty cluster set was blamed on the catalog  ✅ shipped 0.5.44

**Finding.** Two states reached one branch: a run whose clusters recalled no skill, and
a run with **no clusters at all**. Both printed "skill recall returned nothing; check
that `collider sync` has snapshotted upstreams". In the second case recall never ran —
the catalog was fine — and a resumed checkpoint that carried no clusters is how that
state is reached most often.

**Acceptance.**
- zero clusters names that state, and does not mention `collider sync`
- a resume says the checkpoint carried no clusters
- the cluster-with-no-recall case keeps its original warning
- ✅ shipped 0.5.44

## P2 — the evidence window showed "nothing" for "unreadable"  ✅ shipped 0.5.45

**Finding.** `appui.LoadSnapshot` skipped unparseable lines in silence, so a corrupt
`trials.jsonl` or `audit_verdicts.jsonl` rendered as an empty panel — the same output as
a machine where nothing had ever run. The CLI already names these files (`doctor`, and
`outcome` exits 2); the window did not.

**Acceptance.**
- a ledger line that cannot be read is counted and named in `Snapshot.Warnings`
- the overview renders those warnings instead of showing a shorter list silently
- a fresh home warns about nothing
- ✅ shipped 0.5.45

## A — keep hunting: test one unverified assumption per turn  ⏳ open

The 25 versions shipped so far each came from *actually running* an assumption nobody
had checked — the resume gate, the budget gate, the report path, the protocol era. A
backlog item written from reading code has never once produced one.

Untested assumptions still on the list, in the order they would hurt most:
- `patrol` end to end: does an unattended run really do `sync → collide → audit`, and
  does a failure reach a human, or does it fail into a log nobody reads?
- `team pull` against a real remote: drift enforcement, a manifest that moved under the
  member, and what a member sees when the org repo is unreachable.
- `mem push` round trip against the local Nowledge Mem server: does a rejected proposal
  come back as rejected, or as silence?

## B — lift the thinnest package: `internal/appui` at ~43%  ⏳ open

The evidence window is the lowest-covered package in the repo and the least tested by
behaviour. Its pure helpers now have tables, but the views do not: trend, funnel, drill
down, empty states. A wrong number there is a quiet lie in the one place a human goes to
check the machine's work — the same class as the ledger warnings just fixed.

Deliberately second: it is breadth, not depth, and the last six defects all came from
path A.

## P1 — the installed timer was stale and status said "loaded: yes"  ✅ shipped 0.5.46

**Found by reading the install's own data, not the code.** The patrol log ends with
`last successful run 115h0m0s ago (< 144h throttle); skipping` — five fires in a row.
The installed plist fires **daily at 09:00** but carries `--throttle-hours 144`, a flag
this release's `install` no longer writes: it was written on 2026-12-04 by an older
binary. Net effect: a "daily" timer that runs about once every six days, and the only
place that says so is a log line nobody reads.

The tool had no way to notice: `schedule status` printed `loaded: yes` and the raw plist.

**Acceptance.**
- status compares the artifact's flags with the ones this release writes and reports
  `stale` naming each unexpected flag
- a stale throttle is explained in effect ("a daily timer runs about once every 6 days")
- an artifact that matches is reported as matching, and a differing `--days` is not
  mistaken for staleness (it is an install-time choice)
- ✅ shipped 0.5.46

## P2 — "runs every weekly at 09:00"  ✅ shipped 0.5.47

The interval is a key, not a part of speech. Both install paths printed it straight into
a sentence:

```
installed …/com.memory-collider.patrol.plist
runs every weekly at 09:00, log: …
```

**Acceptance.** `daily` reads "every day", `weekly` reads "every Monday", on both
`schedule install` and the task-scheduler path, with a test that fails on the doubled
adverb. ✅ shipped 0.5.47

## P1 — the timer recorded the symlink, not the binary  ✅ shipped 0.5.48, reverted 0.5.49

`os.Executable` reports the path the process was **invoked as**, not the file — measured
through a link it printed the link while `EvalSymlinks` printed the target. A package
manager points `bin/<name>` at a versioned directory and repoints that link on upgrade,
so `schedule install` run through `brew`'s link writes a timer that dies at the next
upgrade: launchd keeps the label loaded and fails to exec it forever.

**Acceptance.** the installed timer names the resolved file; a plain path is left alone;
a test asserts both, and fails when the resolution is removed. ✅ shipped 0.5.48

## P0 — 0.5.48's symlink fix was itself the bug  ✅ shipped 0.5.49

Shipped in 0.5.48 on the theory that a symlinked entry point can go stale. Measured
against the package manager it was written for, the opposite holds:

```
$ ls /opt/homebrew/Caskroom/memory-collider/
0.5.47/                      # 0.3.3/ was DELETED by the upgrade
```

brew's link target is `Caskroom/<name>/<version>/<binary>`, and every upgrade deletes the
old version directory and creates a new one. Resolving therefore writes a path that is
**guaranteed** to vanish at the next upgrade — strictly worse than doing nothing. The
stable artifact is the entry link `/opt/homebrew/bin/<name>`, which brew repoints and
which survives.

**Acceptance.**
- the installed path is the invoked path, absolute, unresolved
- a test simulates an upgrade (delete old cell, create new, repoint link) and asserts the
  written path still exists afterwards
- that test fails when `EvalSymlinks` is put back
- ✅ shipped 0.5.49 (revert)

## P1 — a failed patrol left no record in the very log it pointed at  ✅ shipped 0.5.50

`patrol` never wrote its own log. It printed to stderr and relied on the caller's
redirect, which exists only when launchd (or crontab, or the task scheduler) started it.
A manual run, a diagnostic re-run, or a `collider patrol` from a terminal left **no
trace at all** — while the failure notification told the reader to

> see reports/patrol.log or rerun `collider patrol` in a terminal

for a line that was never written. Success reached the log; failure did not, which is the
one case anyone needs the log for. Same shape as the ledger warnings and the stale timer:
a system that reports "nothing" for "unreadable".

**Acceptance.**
- every failing patrol path appends one line to `reports/patrol.log`, with cause
- the log is appended to, never truncated
- an unwritable log does not turn one failure into another
- ✅ shipped 0.5.50

## P1 — a description rewrite can change a skill's subject, and five measures failed to catch it  ⛔ abandoned

A real stage-2 patch rewrote `user-preferences`' description — a global skill carrying
**thirteen** unrelated cross-project rules — to describe only the "organize a progress
update" rule. Every existing checker passed: trigger matching matched the evidence,
`frontmatterProblem` only demanded a non-empty description, and the other twelve rules
silently stopped being announced to anything that routes on it.

Five measures were built and tested against **all five legitimate `trigger_mismatch`
golden cases plus the real offender**. Every one failed to separate them:

| measure | legitimate cases | the offender | verdict |
|---|---|---|---|
| term survival ≥ 50% | 37.5% – 44.4% | 41% | the offender sits *inside* the legal band |
| lost terms anchored in the body | 1 anchored | 1 anchored | indistinguishable |
| new description's rule coverage | 25% – 100% | 15.4% | too close; any floor is a coin flip |
| coverage delta (new − old) | +0% – +40% | +15.4% | offender is inside the band |
| mean rule-pair Jaccard (cohesion) | 0.000 – 0.036 | 0.0034 | `pos_11` scores 0.0 and is legitimate |

**Why they all failed.** The five legitimate fixes share one shape — the old description
is *too narrow* (`Use only when cutting scheduled bi-weekly minor releases.`) and the fix
*widens* it. Widening necessarily discards the narrow qualifier, so a legitimate fix
loses **more** of the old wording (37.5%) than the offender does (41%). The distinguishing
fact is the *direction* of the scope change, which term statistics cannot see. Matching on
`Use only for/when` would separate them today, but that is fitting this assessor's
phrasing, not a rule: a model that writes "applies solely to Python tracebacks" defeats it.

**Conclusion.** This needs semantic judgement of whether a description's scope still
covers the body's rule set. Token statistics cannot supply it. Not shipped — a checker
that half-works is worse than none, because it makes people believe the class is guarded.
The offending patch was never applied.

**What to do instead, if this returns.** Ask the stage-2 model, in the same call, to
restate which body rules its new description still announces, and refuse when the answer
omits rules that exist. That is a comprehension question with a verifiable answer, not a
similarity threshold.

## P2 — an unplaceable verdict row vanished from two of the three views  ✅ shipped 0.5.51

`audit_verdicts.jsonl` is read once and counted three ways. A row whose `ts` does not
parse reached the per-rule totals and the log, but not the trend chart or the skill
table — the two places a reader actually looks. The same ledger counted twice, the counts
disagreeing, and nothing saying why. The install's current 1385 rows all parse, so this
had not bitten yet; it is the same shape as the pinned binary and the silent ledger skip.

**Acceptance.** unplaceable rows are counted, named in `Snapshot.Warnings` with the views
they are missing from, and a fully timed ledger still warns about nothing.
✅ shipped 0.5.51

## P1 — doctor passed an install that enforcement had blocked  ✅ shipped 0.5.52

Tested `team pull` end to end against a real git repository. Pull, drift detection and
`team status` all work, and `sync` is correctly refused while drifted. But the diagnosis
disagreed with the machine:

```
$ collider team status                 → drift: 1 difference(s)
$ collider sync                        → exit 2
$ collider collide --days 1            → exit 1
$ collider doctor                      → exit 0, team row = WARN
```

With `enforce: true`, a drifted upstream list stops every command that reads the upstream
set. `checkTeamManifest` already distinguishes "no manifest" (warn) from "manifest
unreadable" (fail) on exactly this reasoning — that a corrupt pinned manifest is a state
an enforced team cannot start from. Drift is the same kind of state and was the one left
as a warning, so `doctor` exited 0 on an install that could do nothing.

**Acceptance.**
- enforcement on + drift → `fail`, naming `collider team pull`
- enforcement off + same drift → `warn`, and `sync` is not blocked
- the test asserts the cause first (sync really is refused), then the severity
- ✅ shipped 0.5.52

## How a loop turn works

1. `git status`, `git log -3`, `git tag --sort=-v:refname | head -3` — never
   assume the tree is where this file says it is.
2. Take the first open block above (P0, then P1s, then P2s).
3. Verify the finding still reproduces before fixing it. A stale backlog item is
   worth deleting, not implementing.
4. Fix + test; reverse-verify by re-introducing the defect and watching the test
   fail.
5. `make check` equivalents: `make fmt vet test race`, `collider eval`,
   phase0 unittest, `make cross`, `scripts/check_public_hygiene.sh`,
   `git diff --check` (clear `TMPDIR` — a TMPDIR under `/Users` trips
   `TestProjectFilterDoesNotTreatATitleAsADirectory`).
6. PR → CI → squash merge → release PR → `~/.config/alma/scripts/mc-release.sh x.y.z`.
   Before the release PR, re-read the two external specifications and refresh
   `docs/spec-versions.json` (see the block below): the record expires after 90 days
   and `TestSpecVersionsAreFresh` fails the build when it does.
   Branch protection requires the ten checks **and** an up-to-date branch
   (`strict: true`), so after any other merge run `gh pr update-branch <n>` and wait
   for the fresh run — a merge that raced a green run fails with "10 of 10 required
   status checks are expected" and must be retried.
   The wrapper exports `GITHUB_TOKEN=$(gh auth token)`; plain `make release` fails in
   a shell that has no token, and the overnight loop must not depend on one.
7. Tick the block here with the shipped version, and record anything learned.

## Definition of done

All P0 and P1 blocks ticked with a shipped version, worktree clean, latest tag
equal to HEAD, `make check` green, and every remaining P2 either ticked or
explicitly marked *not doing* with the reason.
