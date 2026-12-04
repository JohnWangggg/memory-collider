#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"

work=$(mktemp -d "${TMPDIR:-/tmp}/collider-gui-e2e.XXXXXX")
pid=""
cleanup() {
  status=$?
  if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
    kill "$pid" 2>/dev/null || true
  fi
  if [ "$status" -eq 0 ]; then
    rm -rf "$work"
  else
    echo "gui e2e artifacts preserved at $work" >&2
  fi
}
trap cleanup EXIT

go build -tags e2e -o "$work/collider" ./cmd/collider
go build -o "$work/mygo-automation" github.com/egoist/mygo/plugins/automation/cmd/mygo-automation

home="$work/home"
userhome="$work/userhome"
mkdir -p "$userhome"
export HOME="$userhome"
MEMORY_COLLIDER_HOME="$home" "$work/collider" init >"$work/init.out" 2>"$work/init.err"

python3 - "$home" <<'PY'
import difflib
import hashlib
import json
import os
import sys

home = sys.argv[1]
config_path = os.path.join(home, "config.yaml")
raw = open(config_path).read()
old = """      - type: claude_code
        path: ~/.claude/skills
        symlink_policy: skip_with_warning
      - type: agents_standard
        path: ~/.agents/skills
        symlink_policy: skip_with_warning"""
new = f"""      - type: claude_code
        path: {home}/out/claude/skills
        symlink_policy: skip_with_warning
      - type: agents_standard
        path: {home}/out/agents/skills
        symlink_policy: skip_with_warning
      - type: agents_md
        path: {home}/out/AGENTS.md
        max_tokens: 300
      - type: cursor
        path: {home}/out/cursor/rules"""
if old not in raw:
    raise SystemExit("default file targets not found in config")
raw = raw.replace(old, new, 1)
source = """  nowledge_mem:
    enabled: true
    mcp_url: http://127.0.0.1:14242/mcp"""
if source not in raw:
    raise SystemExit("default Mem source not found in config")
raw = raw.replace(source, "  nowledge_mem:\n    enabled: false", 1)
target = """      - type: nowledge_mem_mcp
        mcp_url: http://127.0.0.1:14242/mcp
        mode: propose_and_check
"""
if target not in raw:
    raise SystemExit("default Mem target not found in config")
raw = raw.replace(target, "", 1)
open(config_path, "w").write(raw)
os.chmod(config_path, 0o600)

local = """---
name: systematic-debugging
description: Debug by evidence
---

# Systematic Debugging

## Core Rules

- Reproduce the failure.

## Local Constraints

<!-- memory-collider:preserve:start -->
- use uv
<!-- memory-collider:preserve:end -->
"""
patched = local.replace(
    "- Reproduce the failure.",
    "- Reproduce the failure.\n- Read the error verbatim.",
    1,
)
dest = os.path.join(home, "canonical", "global", "systematic-debugging", "SKILL.md")
os.makedirs(os.path.dirname(dest), exist_ok=True)
open(dest, "w").write(local)
os.chmod(dest, 0o600)
diff = "".join(difflib.unified_diff(
    local.splitlines(True), patched.splitlines(True), fromfile="a/SKILL.md", tofile="b/SKILL.md"
))
report = {
    "version": "1",
    "generated_at": "2026-04-02T00:00:00Z",
    "model": "fixture",
    "layout": "test",
    "threads_screened": 0,
    "threads_selected": 0,
    "tokens_scanned": 0,
    "tokens_sent": 0,
    "clusters": [],
    "redactions": {},
    "collisions": [{
        "id": "fixture-accept-001",
        "severity": "high",
        "skill_name": "systematic-debugging",
        "collision_type": "missing_guardrail",
        "confidence": 0.9,
        "evidence_refs": [],
        "rationale": "fixture: missing verbatim-error guardrail",
        "patch_ops": [{
            "op": "append_to_section",
            "file": "SKILL.md",
            "section_heading": "## Core Rules",
            "content": "- Read the error verbatim.",
        }],
        "target_scope": "global",
        "path": dest,
        "base_hash": hashlib.sha256(local.encode()).hexdigest(),
        "patched": patched,
        "diff": diff,
        "tokens_after": 100,
    }],
    "rejected": [],
    "suppressed_by_cap": 0,
    "usage": {},
}
report_path = os.path.join(home, "reports", "collide-gui-e2e.json")
os.makedirs(os.path.dirname(report_path), exist_ok=True)
open(report_path, "w").write(json.dumps(report, ensure_ascii=False, indent=2))
os.chmod(report_path, 0o600)
PY

sock="$work/app.sock"
MEMORY_COLLIDER_HOME="$home" MYGO_AUTOMATION="$sock" \
  "$work/collider" --home "$home" apply --report "$home/reports/collide-gui-e2e.json" --gui \
  >"$work/apply.out" 2>"$work/apply.err" &
pid=$!

ready=0
for _ in $(seq 1 80); do
  if [ -S "$sock" ]; then
    ready=1
    break
  fi
  if ! kill -0 "$pid" 2>/dev/null; then
    echo "apply exited before opening the automation socket" >&2
    cat "$work/apply.out" "$work/apply.err" >&2
    exit 1
  fi
  sleep 0.1
done
if [ "$ready" != 1 ]; then
  echo "automation socket did not appear" >&2
  exit 1
fi

export MYGO_AUTOMATION_SESSION="collider-gui-e2e-$$"
"$work/mygo-automation" open --socket "$sock" >"$work/open.out"
"$work/mygo-automation" snapshot -i >"$work/snapshot.out"
grep -q 'key=accept' "$work/snapshot.out"
grep -q 'key=finish' "$work/snapshot.out"
"$work/mygo-automation" press key=accept --settle >"$work/accept.diff"
grep -q '接受 1' "$work/accept.diff"
"$work/mygo-automation" press key=finish >"$work/finish.out"

wait "$pid"
pid=""

python3 - "$home" <<'PY'
import glob
import hashlib
import json
import os
import sys

home = sys.argv[1]
canonical = os.path.join(home, "canonical", "global", "systematic-debugging", "SKILL.md")
written = open(canonical).read()
if "- Read the error verbatim." not in written:
    raise SystemExit("canonical file does not contain the accepted rule")
if "- use uv" not in written:
    raise SystemExit("canonical file lost its preserve block")

backups = glob.glob(os.path.join(home, "history", "*", "files", "001", "SKILL.md"))
if len(backups) != 1:
    raise SystemExit(f"expected one canonical backup, got {backups}")
backup = open(backups[0]).read()
if "- Read the error verbatim." in backup or "- use uv" not in backup:
    raise SystemExit("backup is not the pre-apply canonical file")
manifests = glob.glob(os.path.join(home, "history", "*", "manifest.json"))
if len(manifests) != 1:
    raise SystemExit(f"expected one history manifest, got {manifests}")

applied_path = os.path.join(home, "state", "applied.jsonl")
rows = [json.loads(line) for line in open(applied_path) if line.strip()]
if len(rows) != 1:
    raise SystemExit(f"expected one applied row, got {len(rows)}")
row = rows[0]
if row["skill"] != "systematic-debugging" or row["collision_type"] != "missing_guardrail":
    raise SystemExit(f"unexpected applied row: {row}")
if row["new_hash"] != hashlib.sha256(written.encode()).hexdigest():
    raise SystemExit("applied row new_hash does not match the written canonical file")
if os.path.exists(os.path.join(home, "state", "decisions.jsonl")):
    raise SystemExit("accept-only run must not write skip/ignore decisions")

for path in [
    os.path.join(home, "out", "claude", "skills", "systematic-debugging", "SKILL.md"),
    os.path.join(home, "out", "agents", "skills", "systematic-debugging", "SKILL.md"),
    os.path.join(home, "out", "AGENTS.md"),
    os.path.join(home, "out", "cursor", "rules", "systematic-debugging.mdc"),
]:
    if not os.path.exists(path):
        raise SystemExit(f"compiled target missing: {path}")
PY

grep -q 'written systematic-debugging' "$work/apply.out"
grep -q '1 guardrail(s) tracked' "$work/apply.err"

echo "gui apply e2e: ok"
