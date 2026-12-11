# Contributing to Memory Collider

> **Before proposing plans or opening PRs (humans & coding agents):** read [`AGENTS.md`](AGENTS.md), [`docs/NORTH_STAR.md`](docs/NORTH_STAR.md), [`docs/ROADMAP.md`](docs/ROADMAP.md), and [`docs/archive/v0.5-drift-audit.md`](docs/archive/v0.5-drift-audit.md) first. New work must advance the re-aligned `v0.7` **External Methodology Collision** milestones (real-world upstream pack compatibility & 4-bucket triage, upstream-aware three-way evolution, Subgraph OKF harness adapters) unless fixing a reproducible P0 crash, privacy, or data-loss defect.

Thanks for your interest! Memory Collider collides security-scanned external methodology packs against local rules and real work traces (+ optional Nowledge Mem graph context) while keeping all local edits human-gated and rollback-able. Correctness and safety invariants matter here just as much as cognitive value — please read this before sending a PR.

The behavioral contract lives in three places that must agree: the in-code comments,
the reference manual (`docs/reference.en.md` / `docs/reference.zh.md`), and the test
suite. Some comments cite section numbers of the original design spec, which is
maintained in Chinese in a private research archive; treat those citations as
historical rationale — the tests are the enforceable contract.

## Build

```bash
go build -o bin/collider ./cmd/collider   # or: make build
go run ./cmd/collider ...           # no build step needed for quick iteration
```

Requires Go (see `go.mod` for the version). Python 3 is needed only for the
`phase0/` evaluation pipeline and its tests.

## Test

```bash
go test ./...          # full Go suite
make check             # the whole CI gate — run this before opening a PR
```

`make check` runs, in order: `gofmt` check, `go vet`, `go test -count=1 ./...`
plus the phase0 Python unittest suite, `go test -race`, and `collider eval` /
`collider eval --bloat` (the 50-case golden eval in mock mode — no network, no keys
needed). CI (`.github/workflows/ci.yml`) runs the same core checks as explicit shell
steps rather than invoking make, because make is not native on every Windows runner;
the non-race `go test` pass is the local extra. If make is unavailable, run the
underlying commands from `Makefile` individually. `TestCIAndMakefileRunTheSameGates`
keeps the Makefile/CI overlap mechanical.

`make cross` verifies the binary builds for linux/amd64, linux/arm64,
darwin/arm64, windows/amd64 — platform-specific code must compile everywhere.

## Code style

- **Comments explain WHY, not WHAT.** Read `internal/paths/atomic.go` or
  `internal/upstream/scan.go` for the tone: comments record the incident or
  reasoning behind a decision ("a rename across filesystems is not atomic, so
  the temp file must be created beside the target"), not a restatement of the code.
- English comments and commit messages.
- **Atomic writes only.** Any state or target file write goes through
  `internal/paths` (`WriteFile` / `WriteSecretFile`): same-directory temp file →
  fsync → chmod → rename. Never write with plain `os.WriteFile` to a file a
  reader might observe mid-write.
- Secrets never touch disk or config: `api_key` in config is always `${ENV_VAR}`,
  expanded in memory only. Never log conversation text or request bodies —
  `--debug-unsafe` is the single, loudly-warned exception.
- `--json` is a contract: when set, stdout carries exactly one JSON document;
  progress and warnings go to stderr; empty results still produce a document.
- Errors that can be distinguished must be distinguished: a read permission
  error is not "file missing"; "nothing matched the filter" is not "success, no
  changes". Silent fallbacks that flip a security decision are bugs.
- **A privacy decision is its return value.** `filterWithheldThreads`,
  `settleProjects`, `settleCheckpointProjects` and `SendableClusters` answer
  whether conversation text may leave the machine; calling one as a bare
  statement, or assigning the whole result to blanks, disables the gate while
  still looking like it ran. `TestProductionNeverDiscardsAPrivacyDecision`
  fails the build on both spellings — add any new predicate to its list.
- Keep it simple. No new abstraction layers or dependencies without a clear need —
  check `go.mod` before assuming a dependency is acceptable.

## Adding a trace source adapter

Trace sources live in `internal/trace/` (`mcp.go` for Nowledge Mem, `logs.go`
for Claude Code JSONL, `opencode.go`, `cursor.go`). To add one:

1. Normalize the source into `trace.Thread` / `trace.Message` (see `trace.go`).
   Only absolute paths may go into `ProjectHint` — never prose titles.
2. Wire it into the config as `local_sources.<name>` with an `enabled` flag that
   genuinely stops all reads when false.
3. Respect the watermark mechanism (`(adapter, space, thread_id, last_message_index)`)
   so sliding `--days` windows don't re-extract old conversations.
4. Participate in dedup (`dedup.go`) if another source can record the same session.
5. Add tests with realistic fixtures; read-only access to user data is mandatory.

## Adding an upstream type

Upstream subscription types (`git`, `local_dir`, `raw_url`, `okf`) live in
`internal/upstream/` (`fetch.go`, `sync.go`, `okf.go`, `raw.go`). A new type must:

1. Snapshot into `cache/bases/<upstream>/<skill>/` and lock into `lockfile.json`.
2. Pass the static security scan (`scan.go`) before any model reads the content —
   upstream text is attacker-controlled input.
3. Fail in isolation: one unreachable upstream must not affect other subscriptions.

## Key invariants not to break

`docs/reference.en.md` has the full list ("Key invariants"). The ones most often at risk
in PRs: structured patch ops only (never line-number diffs); preserve zones are
read-only; one write transaction = one stamp shared by canonical and all targets;
budgets are checked before requests, not after; blocked/refused outcomes mean
exit code 2.

## Pull requests

- Run `make check` locally first (or the underlying Makefile commands where make is unavailable); it covers the same core checks CI spells out explicitly.
- One concern per PR. Refactors welcome only when they serve the PR's purpose.
- Describe the user-visible behavior change and how you verified it. If the
  change affects the collision pipeline, confirm `collider eval` (mock) still passes —
  the golden set must match `phase0/` byte-for-byte (`TestEmbeddedSetMatchesPhase0`
  and `TestPromptsMatchThePhase0Copy` enforce this).
- Never include real session data, secrets, or personal paths in tests, fixtures,
  or commit messages.
- Bug fixes: a regression test that fails without the fix is strongly preferred.
