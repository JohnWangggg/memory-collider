"""Stage 0 deterministic friction pre-filter & Claude Code JSONL loader (0 LLM cost)."""

from __future__ import annotations

import json
import re
from dataclasses import dataclass, field, replace
from pathlib import Path
from typing import Any, Dict, List, Optional, Tuple

from .redactor import Redactor, RedactionStats


@dataclass
class ThreadMessage:
    index: int
    role: str  # user | assistant | tool
    content: str
    timestamp: str = ""
    tool_name: str = ""
    is_error: bool = False


@dataclass
class ConversationThread:
    thread_id: str
    source_adapter: str  # nowledge_mem | claude_code
    space_id: str = "default"
    project_hint: str = ""
    timestamp: str = ""
    messages: List[ThreadMessage] = field(default_factory=list)
    skill_outcome: Optional[str] = None  # failed | completed_with_deviation | abandoned | completed
    origin_source: str = ""  # e.g. omp / cursor / alma — the real adapter sub-source, for reporting


@dataclass
class Stage0Decision:
    thread_id: str
    passed: bool
    friction_score: float
    signals: List[str]
    tool_error_count: int
    estimated_tokens: int
    redaction_stats: RedactionStats


_CORRECTION_PATTERNS = [
    # `revert` / `rollback` are deliberately absent: on real trajectories they matched
    # grep patterns the user typed and prose about a `rollback` subcommand. Actual
    # revert intent is covered by _REVERT_COMMAND_RE, which is role-scoped.
    re.compile(r"(?i)\b(stop guessing|wrong approach|don'?t guess|still failing|same error|that broke|not what i asked|didn'?t work|try again)\b"),
    # `不对` alone matched the genuine question 「证书和 IP 对不对得上」; require it not
    # be part of a 对不对 / 不对齐 / 不对称 construction.
    re.compile(r"(别猜|别再猜|不是这个意思|又错了|还是报错|回滚|撤销|先看日志|先跑测试|没生效|越改越乱|引入了新\s*bug|死循环|怎么又|(?<![对])不对(?![得齐称上]))"),
]

_REVERT_COMMAND_RE = re.compile(r"(?i)\b(git\s+(?:checkout|reset|revert|restore)|rollback)\b")


def estimate_tokens(text: str) -> int:
    """Rough bilingual token estimator (handles ASCII words & CJK characters)."""
    if not text:
        return 0
    cjk = sum(1 for ch in text if "\u4e00" <= ch <= "\u9fff")
    other = len(text) - cjk
    return max(1, int(cjk * 1.5 + other / 4.0))


def evaluate_thread_stage0(
    thread: ConversationThread,
    redactor: Optional[Redactor] = None,
    min_score: float = 1.0,
) -> Tuple[ConversationThread, Stage0Decision]:
    """Deterministically score friction signals and redact messages before any LLM call."""
    active_redactor = redactor or Redactor()
    agg_stats = RedactionStats()
    redacted_messages: List[ThreadMessage] = []

    score = 0.0
    signals: List[str] = []
    tool_error_count = 0
    consecutive_errors = 0
    max_consecutive_errors = 0
    user_correction_hits = 0
    revert_hits = 0
    tool_error_commands: Dict[str, int] = {}
    total_chars = 0

    for msg in thread.messages:
        clean_content, st = active_redactor.redact(msg.content)
        agg_stats.secrets_masked += st.secrets_masked
        agg_stats.ips_domains_masked += st.ips_domains_masked
        agg_stats.entropy_masked += st.entropy_masked
        agg_stats.custom_terms_masked += st.custom_terms_masked
        total_chars += len(clean_content)

        redacted_messages.append(
            ThreadMessage(
                index=msg.index,
                role=msg.role,
                content=clean_content,
                timestamp=msg.timestamp,
                tool_name=msg.tool_name,
                is_error=msg.is_error,
            )
        )

        if msg.is_error:
            tool_error_count += 1
            consecutive_errors += 1
            max_consecutive_errors = max(max_consecutive_errors, consecutive_errors)
            key = msg.tool_name or "tool"
            tool_error_commands[key] = tool_error_commands.get(key, 0) + 1
        elif msg.role == "tool":
            consecutive_errors = 0

        if msg.role == "user":
            if any(p.search(clean_content) for p in _CORRECTION_PATTERNS):
                user_correction_hits += 1

        # Revert evidence only counts where a revert was actually *asked for* (user turn)
        # or *invoked* (tool call). Prose that merely mentions `rollback` and git's own
        # `(use "git restore <file>..." to discard)` help text are not friction.
        if msg.role == "user" or (msg.role == "assistant" and msg.tool_name):
            if _REVERT_COMMAND_RE.search(clean_content):
                revert_hits += 1

    if max_consecutive_errors >= 2:
        score += 1.5
        signals.append(f"consecutive_tool_errors:{max_consecutive_errors}")
    elif tool_error_count >= 2:
        score += 1.0
        signals.append(f"multiple_tool_errors:{tool_error_count}")

    repeated_tools = {k: v for k, v in tool_error_commands.items() if v >= 3}
    if repeated_tools:
        score += 1.0
        signals.append(f"repeated_tool_failures:{repeated_tools}")

    if user_correction_hits >= 1:
        score += 1.2 * min(user_correction_hits, 3)
        signals.append(f"user_corrections:{user_correction_hits}")

    if revert_hits >= 1:
        score += 1.0
        signals.append(f"revert_signals:{revert_hits}")

    if thread.skill_outcome in {"failed", "completed_with_deviation", "abandoned"}:
        score += 2.0
        signals.append(f"skill_outcome:{thread.skill_outcome}")

    if len(thread.messages) >= 16 and (tool_error_count >= 1 or user_correction_hits >= 1):
        score += 0.5
        signals.append(f"extended_turns:{len(thread.messages)}")

    redacted_thread = ConversationThread(
        thread_id=thread.thread_id,
        source_adapter=thread.source_adapter,
        space_id=thread.space_id,
        project_hint=thread.project_hint,
        timestamp=thread.timestamp,
        messages=redacted_messages,
        skill_outcome=thread.skill_outcome,
    )

    decision = Stage0Decision(
        thread_id=thread.thread_id,
        passed=score >= min_score,
        friction_score=round(score, 2),
        signals=signals,
        tool_error_count=tool_error_count,
        estimated_tokens=estimate_tokens("\n".join(m.content for m in redacted_messages)),
        redaction_stats=agg_stats,
    )
    return redacted_thread, decision


def load_claude_code_jsonl(path: Path, space_id: str = "default") -> ConversationThread:
    """Parse a Claude Code session JSONL (~/.claude/projects/<proj>/<session>.jsonl)."""
    messages: List[ThreadMessage] = []
    project_hint = ""
    first_ts = ""
    session_id = path.stem

    with path.open("r", encoding="utf-8", errors="replace") as fh:
        idx = 0
        for raw_line in fh:
            line = raw_line.strip()
            if not line:
                continue
            try:
                rec: Dict[str, Any] = json.loads(line)
            except json.JSONDecodeError:
                continue

            if not project_hint and isinstance(rec.get("cwd"), str):
                project_hint = rec["cwd"]
            ts = str(rec.get("timestamp", ""))
            if not first_ts and ts:
                first_ts = ts

            msg_obj = rec.get("message") if isinstance(rec.get("message"), dict) else rec
            role = str(msg_obj.get("role", rec.get("type", ""))).lower()
            content = msg_obj.get("content", "")

            if isinstance(content, str) and content.strip():
                if role in {"user", "assistant"}:
                    messages.append(ThreadMessage(index=idx, role=role, content=content[:4000], timestamp=ts))
                    idx += 1
            elif isinstance(content, list):
                for block in content:
                    if not isinstance(block, dict):
                        continue
                    btype = block.get("type", "")
                    if btype == "text" and isinstance(block.get("text"), str):
                        text = block["text"].strip()
                        if text and role in {"user", "assistant"}:
                            messages.append(ThreadMessage(index=idx, role=role, content=text[:4000], timestamp=ts))
                            idx += 1
                    elif btype == "tool_use":
                        tname = str(block.get("name", "tool"))
                        tinput = json.dumps(block.get("input", {}), ensure_ascii=False)[:1000]
                        messages.append(
                            ThreadMessage(
                                index=idx,
                                role="assistant",
                                content=f"[tool_use:{tname}] {tinput}",
                                timestamp=ts,
                                tool_name=tname,
                            )
                        )
                        idx += 1
                    elif btype == "tool_result":
                        is_err = bool(block.get("is_error", False))
                        raw_res = block.get("content", "")
                        if isinstance(raw_res, list):
                            res_text = " ".join(
                                str(item.get("text", "")) for item in raw_res if isinstance(item, dict)
                            )
                        else:
                            res_text = str(raw_res)
                        # Keep head + tail so compiler errors at bottom are preserved
                        if len(res_text) > 2000:
                            res_text = res_text[:800] + "\n...[truncated]...\n" + res_text[-1000:]
                        messages.append(
                            ThreadMessage(
                                index=idx,
                                role="tool",
                                content=res_text,
                                timestamp=ts,
                                tool_name=str(block.get("tool_use_id", "tool")),
                                is_error=is_err,
                            )
                        )
                        idx += 1

    return ConversationThread(
        thread_id=f"claude-code-{session_id}",
        source_adapter="claude_code",
        space_id=space_id,
        project_hint=project_hint,
        timestamp=first_ts,
        messages=messages,
    )


def trim_thread_for_replay(
    thread: ConversationThread,
    max_messages: int,
    error_window: int = 3,
    head_keep: int = 2,
) -> ConversationThread:
    """
    Cut a thread down to the part Stage 1 must see: how the work started and where it broke.

    Real threads put their tool failures near the end; head-truncation drops exactly the
    region Stage 1 extracts friction from. This keeps the opening `head_keep` messages for
    intent, a `±error_window` window around every error message, then fills the remaining
    budget from the newest turns back. Original `index` values are preserved so evidence
    references stay traceable to the source thread.
    """
    if max_messages < 1:
        raise ValueError("max_messages must be >= 1")
    if len(thread.messages) <= max_messages:
        return thread

    total = len(thread.messages)
    keep = set(range(min(head_keep, total)))
    # Newest errors first: they are the friction that ended the session.
    for pos in range(total - 1, -1, -1):
        if not thread.messages[pos].is_error:
            continue
        for offset in range(error_window + 1):
            for cand in (pos - offset, pos + offset):
                if 0 <= cand < total and len(keep) < max_messages:
                    keep.add(cand)

    pos = total - 1
    while len(keep) < max_messages and pos >= 0:
        keep.add(pos)
        pos -= 1

    return replace(thread, messages=[thread.messages[i] for i in sorted(keep)])
