"""Nowledge Mem thread adapter (nmem CLI degradation path, zero external deps).

Design ref: 设计规格 §6.2 — the Streamable-HTTP MCP route is the P0 target, but the
sanctioned degradation path when MCP is unreachable is the `nmem --json` CLI. Phase 0
uses that path directly: one subprocess per call (~22 ms measured), stdlib only.

Real threads carry only `user` / `assistant` roles. Tool activity is flattened into
assistant text, so this adapter reconstructs a tool-oriented message stream:

    [thinking] / Thinking:            -> assistant reasoning prose
    [Tool: bash] / [Tool use: Read]   -> assistant tool_call (queued)
    [Tool: Bash: rtk ls -la]          -> assistant tool_call with inline invocation
    <following marker-less message>   -> tool output, bound FIFO to the queued call
    [path/to/file#A1B2] + "12: ..."   -> tool output (line-numbered dump)

Error detection therefore has to run on *output* blocks only, and must ignore
line-numbered dump lines — those contain source code such as `error_codes.append(...)`
and `except ValueError:` which are not failures.
"""

from __future__ import annotations

import json
import re
import subprocess
from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional, Sequence

from .stage0 import ConversationThread, ThreadMessage


class NmemUnavailableError(RuntimeError):
    """Raised when the `nmem` CLI is missing, unreachable, or returns unusable JSON."""


# --- CLI plumbing -------------------------------------------------------------

def _run_nmem(args: Sequence[str], timeout_sec: float = 30.0) -> Any:
    try:
        proc = subprocess.run(
            ["nmem", *args],
            capture_output=True,
            text=True,
            timeout=timeout_sec,
        )
    except FileNotFoundError as exc:  # pragma: no cover - host without nmem
        raise NmemUnavailableError("`nmem` CLI not found on PATH") from exc
    except subprocess.TimeoutExpired as exc:
        raise NmemUnavailableError(f"`nmem {' '.join(args)}` timed out after {timeout_sec}s") from exc

    if proc.returncode != 0:
        raise NmemUnavailableError(
            f"`nmem {' '.join(args)}` failed (exit {proc.returncode}): {proc.stderr.strip()[:400]}"
        )
    try:
        return json.loads(proc.stdout)
    except json.JSONDecodeError as exc:
        raise NmemUnavailableError(
            f"`nmem {' '.join(args)}` returned non-JSON output: {proc.stdout[:200]!r}"
        ) from exc


@dataclass
class NmemThreadSummary:
    thread_id: str
    title: str
    source: str
    space_id: str
    total_messages: int


def list_threads(
    limit: int = 40,
    offset: int = 0,
    source: Optional[str] = None,
    space: Optional[str] = None,
) -> List[NmemThreadSummary]:
    """List threads via `nmem threads list --json`."""
    args = ["threads", "list", "-n", str(limit), "--offset", str(offset), "--json"]
    if source:
        args += ["--source", source]
    if space:
        args += ["--space", space]
    payload = _run_nmem(args)
    out: List[NmemThreadSummary] = []
    for row in payload.get("threads", []):
        out.append(
            NmemThreadSummary(
                thread_id=str(row.get("thread_id") or row.get("id") or ""),
                title=str(row.get("title", "")),
                source=str(row.get("source", "")),
                space_id=str(row.get("space_id", "default")),
                total_messages=int(row.get("messages") or row.get("total_messages") or 0),
            )
        )
    return [t for t in out if t.thread_id]


def fetch_thread_pages(
    thread_id: str,
    max_messages: int = 200,
    page_size: int = 200,
    content_limit: Optional[int] = None,
) -> Dict[str, Any]:
    """Fetch up to `max_messages` messages of one thread, paging with --offset.

    `max_messages=0` means no cap: page until the CLI stops returning messages.
    """
    merged: Dict[str, Any] = {}
    messages: List[Dict[str, Any]] = []
    offset = 0
    while max_messages < 1 or offset < max_messages:
        want = page_size if max_messages < 1 else min(page_size, max_messages - offset)
        args = ["threads", "show", thread_id, "-j", "-n", str(want), "--offset", str(offset)]
        if content_limit:
            args += ["--content-limit", str(content_limit)]
        page = _run_nmem(args)
        if not merged:
            merged = {k: v for k, v in page.items() if k != "messages"}
        batch = page.get("messages", [])
        if not batch:
            break
        messages.extend(batch)
        offset += len(batch)
        if len(batch) < want:
            break
    merged["messages"] = messages
    return merged


# --- flattened-content parsing ------------------------------------------------

# `[Tool: bash]`, `[Tool use: Read]`, `[Tool: Bash: rtk ls -la; echo ---]`
_TOOL_CALL_RE = re.compile(r"^\s*\[(?:Tool use|Tool|tool_use):\s*(?P<name>[^\]\n:]+)(?::\s*(?P<arg>[^\]\n]*))?\]\s*$")
_THINKING_RE = re.compile(r"^\s*(?:\[thinking\]|Thinking:)\s*$")
_THINKING_PREFIX_RE = re.compile(r"^\s*(?:\[thinking\]|Thinking:)")
# `[run_asset_base_buckets.py#1DE0]` / `[logs/x.log#4C48]` — file dump header
_DUMP_HEADER_RE = re.compile(r"^\s*\[(?P<path>[^\]#\n]+)#(?P<digest>[0-9A-Fa-f]{4})\]\s*$")
# `12: code` / `*12: code` / `12- old` / `12+ new`
_NUMBERED_LINE_RE = re.compile(r"^\s*[*+-]?\d+[:+-]")
_PRIOR_CONTEXT_MARK = "=== Previous Conversation Context ==="
# Transcript sources that keep the `[Tool use: X]` lines but never store the tool output.
_OUTPUT_DROPPING_SOURCES = frozenset({"cursor", "ai now", "alma"})

# Output-only failure signatures. Line-numbered dump lines are stripped first so that
# source code (`except ValueError:`, `error_codes.append(...)`) never trips these.
_ERROR_SIGNATURES: List[tuple[str, re.Pattern[str]]] = [
    ("traceback", re.compile(r"Traceback \(most recent call last\)")),
    ("py_exception", re.compile(r"^\s*[A-Za-z_][\w.]*(?:Error|Exception)\s*:\s+\S")),
    ("cmd_not_found", re.compile(r"(?i)\bcommand not found\b")),
    ("no_such_file", re.compile(r"(?i)\bno such file or directory\b")),
    ("permission_denied", re.compile(r"(?i)\bpermission denied\b")),
    ("nonzero_exit", re.compile(r"(?i)\bexit(?:ed)? (?:code|status)\b[^\n]{0,6}?\b[1-9]\d*\b")),
    ("compiler_error", re.compile(r"^\s*(?:error\[E\d{3}\]|error:|fatal error:)")),
    ("test_failure", re.compile(r"(?m)^(?:=+\s*FAILURES\s*=+|\d+ failed\b|\w+(?:\.\w+)*:\s*FAIL)")),
    ("panic", re.compile(r"^\s*panic:")),
    ("signal_crash", re.compile(r"(?i)\bsegmentation fault\b|\bSIGSEGV\b|\bSIGABRT\b|\bSIGKILL\b")),
    ("server_error", re.compile(r"\bHTTP[/ ]?\d?(?:50[0-4]|429)\b|\bError Domain=|\bWCErrorCode\w*")),
]


def detect_output_errors(text: str) -> List[str]:
    """Return the error labels present in a tool-output block (empty when clean)."""
    cleaned = "\n".join(line for line in text.splitlines() if not _NUMBERED_LINE_RE.match(line))
    if not cleaned.strip():
        return []
    return [label for label, pattern in _ERROR_SIGNATURES if pattern.search(cleaned)]


def _split_assistant_content(content: str) -> tuple[List[tuple[str, str, str]], List[str]]:
    """
    Split one assistant message into (kind, name, body) parts.

    kind is 'prose' | 'tool_call' | 'output'. Also returns the ordered tool names
    declared in this message so the caller can pair later output blocks FIFO.
    """
    lines = content.splitlines()
    parts: List[tuple[str, str, str]] = []
    declared: List[str] = []
    buf: List[str] = []
    current_kind = "prose"
    current_name = ""

    def flush() -> None:
        body = "\n".join(buf).strip("\n")
        if body.strip():
            parts.append((current_kind, current_name, body))

    for line in lines:
        call = _TOOL_CALL_RE.match(line)
        if call:
            flush()
            buf = []
            name = call.group("name").strip()
            arg = (call.group("arg") or "").strip()
            declared.append(name)
            parts.append(("tool_call", name, arg))
            current_kind, current_name = "prose", ""
            continue
        if _THINKING_RE.match(line):
            flush()
            buf = []
            current_kind, current_name = "prose", ""
            continue
        buf.append(line)
    flush()
    return parts, declared


def parse_thread_payload(
    payload: Dict[str, Any],
    space_id: Optional[str] = None,
    keep_prior_context: bool = False,
    max_messages: Optional[int] = None,
) -> ConversationThread:
    """Convert one `nmem threads show --json` payload into a Stage 0 ConversationThread."""
    raw_messages = payload.get("messages", [])
    if max_messages is not None:
        raw_messages = raw_messages[:max_messages]

    session_space = space_id or str(payload.get("space_id") or "default")
    thread_id = str(payload.get("thread_id") or payload.get("id") or "nmem-unknown")

    out: List[ThreadMessage] = []
    pending_calls: List[str] = []
    idx = 0
    first_ts = ""
    # Some sources record the tool-call lines but drop every output (`cursor`, `AI Now`,
    # `alma`), so an assistant message there is prose — scanning it as tool output
    # fabricates errors. `omp` / `grok` do keep outputs as their own messages.
    binds_outputs = str(payload.get("source") or "").lower() not in _OUTPUT_DROPPING_SOURCES

    for raw in raw_messages:
        role = str(raw.get("role", "")).lower()
        content = str(raw.get("content", "") or "")
        ts = str(raw.get("timestamp") or "")
        if not first_ts and ts:
            first_ts = ts
        if not content.strip():
            continue

        if role == "user":
            if content.lstrip().startswith(_PRIOR_CONTEXT_MARK) and not keep_prior_context:
                # `omp` embeds a compacted earlier transcript here; it is history, not
                # fresh friction, and replayed [Tool: ...] lines inside it are decoys.
                continue
            out.append(ThreadMessage(index=idx, role="user", content=content, timestamp=ts))
            idx += 1
            continue

        if role != "assistant":
            continue

        parts, declared = _split_assistant_content(content)

        if binds_outputs and not declared and not _THINKING_PREFIX_RE.search(content) and pending_calls:
            # Bare assistant message while a tool call is outstanding: this is the
            # flattened tool output (directory listing, log tail, diff, dump header...).
            bound = pending_calls.pop(0)
            out.append(
                ThreadMessage(
                    index=idx,
                    role="tool",
                    content=content[:4000],
                    timestamp=ts,
                    tool_name=bound,
                    is_error=bool(detect_output_errors(content)),
                )
            )
            idx += 1
            continue

        if declared and binds_outputs:
            pending_calls.extend(declared)

        for kind, name, body in parts:
            if kind == "tool_call":
                rendered = f"[tool_call:{name}] {body}".strip()
                out.append(
                    ThreadMessage(index=idx, role="assistant", content=rendered[:4000], timestamp=ts, tool_name=name)
                )
                idx += 1
            elif _DUMP_HEADER_RE.match(body.splitlines()[0] if body.splitlines() else "") and pending_calls:
                bound = pending_calls.pop(0)
                out.append(
                    ThreadMessage(
                        index=idx,
                        role="tool",
                        content=body[:4000],
                        timestamp=ts,
                        tool_name=bound,
                        is_error=bool(detect_output_errors(body)),
                    )
                )
                idx += 1
            else:
                out.append(ThreadMessage(index=idx, role="assistant", content=body[:4000], timestamp=ts))
                idx += 1

    return ConversationThread(
        thread_id=thread_id,
        source_adapter="nowledge_mem",
        space_id=session_space,
        project_hint=str(payload.get("title") or ""),
        timestamp=first_ts or str(payload.get("created_at") or ""),
        messages=out,
        origin_source=str(payload.get("source") or ""),
    )


def load_nowledge_mem_thread(
    thread_id: str,
    space_id: Optional[str] = None,
    max_messages: int = 200,
    content_limit: Optional[int] = 6000,
    keep_prior_context: bool = False,
) -> ConversationThread:
    """Fetch one real thread over the nmem CLI and adapt it for Stage 0."""
    payload = fetch_thread_pages(thread_id, max_messages=max_messages, content_limit=content_limit)
    return parse_thread_payload(payload, space_id=space_id, keep_prior_context=keep_prior_context)


def load_nowledge_mem_threads(
    limit: int = 10,
    source: Optional[str] = None,
    space: Optional[str] = None,
    max_messages: int = 200,
    min_messages: int = 16,
    content_limit: Optional[int] = 6000,
) -> List[ConversationThread]:
    """Fetch up to `limit` real threads (largest first) for a real-trajectory replay.

    `max_messages=0` loads every message, which is what Stage 0 wants: it is free and
    deterministic, and friction in long threads sits far past any head-truncation point.
    Bound the Stage 1 payload afterwards with `trim_thread_for_replay`.
    """
    summaries = list_threads(limit=max(limit * 3, limit), source=source, space=space)
    summaries = [s for s in summaries if s.total_messages >= min_messages]
    summaries.sort(key=lambda s: s.total_messages, reverse=True)
    threads: List[ConversationThread] = []
    for summary in summaries[:limit]:
        threads.append(
            load_nowledge_mem_thread(
                summary.thread_id,
                space_id=summary.space_id,
                max_messages=max_messages,
                content_limit=content_limit,
            )
        )
    return threads


def adapter_available(timeout_sec: float = 10.0) -> bool:
    """True when the nmem CLI answers a trivial list call."""
    try:
        _run_nmem(["threads", "list", "-n", "1", "--json"], timeout_sec=timeout_sec)
        return True
    except NmemUnavailableError:
        return False
