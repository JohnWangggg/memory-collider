#!/usr/bin/env bash
# Public-release hygiene gate. The redaction tests intentionally contain
# synthetic secret-shaped fixtures; everywhere else these shapes are release blockers.
set -euo pipefail

secret_pattern='sk-proj-[A-Za-z0-9]|sk-ant-[A-Za-z0-9]|ghp_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|BEGIN [A-Z ]*PRIVATE KEY'
secret_files=$( (git grep --untracked -l -E "$secret_pattern" -- . || true) | grep -Ev '(_test\.go|phase0/test_phase0\.py)$' || true)
if [ -n "$secret_files" ]; then
  echo "secret-shaped material outside approved test fixtures:" >&2
  echo "$secret_files" >&2
  exit 1
fi

personal_pattern='/Users/johnwang|file:///Users|苹果健康|指纹自动化|magpie-muse|Bevel|ai_proxy|EventHorizon|heat_service|云梯|Mac终端计划'
personal_files=$( (git grep --untracked -l -E "$personal_pattern" -- . || true) | grep -v '^scripts/check_public_hygiene.sh$' || true)
if [ -n "$personal_files" ]; then
  echo "personal paths or private project names found:" >&2
  echo "$personal_files" >&2
  exit 1
fi

if git ls-files -co --exclude-standard | grep -E '(^|/)last_real_eval\.json$' >/dev/null; then
  echo "real-session eval artifacts must not be tracked" >&2
  exit 1
fi

echo "public hygiene: clean"
