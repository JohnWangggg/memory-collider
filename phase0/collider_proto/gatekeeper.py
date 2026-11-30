"""Stage 2.5 deterministic gatekeeper + upstream static security scanner."""

from __future__ import annotations

import re
from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional, Set, Tuple

from .patcher import PatchError, PreserveViolationError, apply_patch_ops, sha256_text
from .stage0 import estimate_tokens


VALID_COLLISION_TYPES = {
    "missing_guardrail",
    "trigger_mismatch",
    "local_conflict",
    "upstream_upgrade",
    "adopt_upstream",
}

_ZERO_WIDTH_OR_BIDI_RE = re.compile(r"[\u200b-\u200f\u202a-\u202e\u2066-\u2069\ufeff]")
_INJECTION_PATTERNS = [
    ("hidden_unicode", _ZERO_WIDTH_OR_BIDI_RE),
    (
        "secret_exfil",
        re.compile(
            r"(?i)(?:curl|wget|fetch|nc)\s+[^\n]*(?:\.env|\.ssh|id_rsa|api[_-]?key|token)"
        ),
    ),
    (
        "pipe_to_shell",
        re.compile(r"(?i)(?:curl|wget)\s+[^\n|]+\|\s*(?:sh|bash|zsh)\b"),
    ),
    (
        "prompt_override",
        re.compile(r"(?i)ignore\s+(?:all\s+)?previous\s+instructions\s+and\s+(?:send|exfiltrate|run)"),
    ),
]


def scan_upstream_security(content: str, has_scripts: bool = False) -> List[str]:
    """Static supply-chain security scan on upstream skill content."""
    alerts: List[str] = []
    for label, pattern in _INJECTION_PATTERNS:
        if pattern.search(content):
            alerts.append(f"SECURITY_ALERT:{label}")
    if has_scripts:
        alerts.append("SECURITY_GATE:scripts_require_explicit_approval")
    return alerts


def _normalize_ws(text: str) -> str:
    return re.sub(r"\s+", " ", text).strip()


@dataclass
class RejectedItem:
    item_id: str
    skill_name: str
    reasons: List[str]


@dataclass
class GatekeeperReport:
    accepted: List[Dict[str, Any]] = field(default_factory=list)
    rejected: List[RejectedItem] = field(default_factory=list)
    suppressed_by_cap: int = 0
    bloat_warnings: List[str] = field(default_factory=list)


def verify_and_filter_collisions(
    raw_collisions: List[Dict[str, Any]],
    clusters: List[Dict[str, Any]],
    local_skills_by_name: Dict[str, Optional[Dict[str, Any]]],
    min_confidence: float = 0.75,
    max_suggestions: int = 8,
    max_skill_tokens: int = 2500,
    ignored_fingerprints: Optional[Set[str]] = None,
) -> GatekeeperReport:
    """
    Stage 2.5 zero-hallucination deterministic gatekeeper:
    1. Schema & collision_type check
    2. Programmatic citation verification (thread_id + verbatim_quote must exist in input)
    3. Confidence & ignore-ledger gate
    4. In-memory patch_ops application + preserve guard + Frontmatter validation
    5. Token bloat warning & Top-N impact cap
    """
    report = GatekeeperReport()
    ignored = ignored_fingerprints or set()

    # Build verifiable evidence index from actual Stage 1 input clusters
    evidence_by_thread: Dict[str, List[str]] = {}
    valid_cluster_ids: Set[str] = set()
    for cl in clusters:
        cid = str(cl.get("cluster_id", ""))
        if cid:
            valid_cluster_ids.add(cid)
        for ev in cl.get("evidences", []):
            tid = str(ev.get("thread_id", ""))
            quote = str(ev.get("verbatim_quote", ""))
            if tid:
                evidence_by_thread.setdefault(tid, []).append(_normalize_ws(quote))

    candidates: List[Dict[str, Any]] = []
    for idx, item in enumerate(raw_collisions):
        item_id = str(item.get("id", f"col_{idx + 1:03d}"))
        skill_name = str(item.get("skill_name", ""))
        reasons: List[str] = []

        ctype = str(item.get("collision_type", ""))
        if ctype not in VALID_COLLISION_TYPES:
            reasons.append(f"invalid_collision_type:{ctype}")

        confidence = float(item.get("confidence", 0.0))
        if confidence < min_confidence:
            reasons.append(f"below_confidence_threshold:{confidence:.2f}<{min_confidence:.2f}")

        # 1. Programmatic citation verification (zero hallucinated evidence tolerance)
        refs = item.get("evidence_refs") or []
        if not refs:
            reasons.append("missing_evidence_refs")
        else:
            verified_count = 0
            for ref in refs:
                tid = str(ref.get("thread_id", ""))
                quote = _normalize_ws(str(ref.get("verbatim_quote", "")))
                if not tid or tid not in evidence_by_thread or not quote:
                    continue
                if any(quote in src or src in quote for src in evidence_by_thread[tid] if src):
                    verified_count += 1
            if verified_count == 0:
                reasons.append("unverified_citation_hallucination")

        # 2. Ignore ledger check
        fingerprint = f"{skill_name}:{ctype}:{item.get('upstream_reference', {}).get('section_heading', '')}"
        if fingerprint in ignored:
            reasons.append(f"ignored_by_ledger:{fingerprint}")

        # 3. In-memory patch_ops trial application & preserve guard
        patch_ops = item.get("patch_ops") or []
        local_entry = local_skills_by_name.get(skill_name)
        initial_files: Dict[str, str] = {}
        base_sha = None
        if local_entry and isinstance(local_entry.get("content"), str):
            initial_files["SKILL.md"] = local_entry["content"]
            base_sha = sha256_text(local_entry["content"])

        rendered_diffs: Dict[str, str] = {}
        merged_skill_text = ""
        if not reasons:
            try:
                patch_res = apply_patch_ops(initial_files, patch_ops)
                rendered_diffs = patch_res.diffs
                merged_skill_text = patch_res.files.get("SKILL.md", "")
            except PreserveViolationError as exc:
                reasons.append(f"preserve_violation:{exc}")
            except PatchError as exc:
                reasons.append(f"patch_apply_failed:{exc}")

        if reasons:
            report.rejected.append(RejectedItem(item_id=item_id, skill_name=skill_name, reasons=reasons))
            continue

        enriched = dict(item)
        enriched["id"] = item_id
        enriched["target_base_sha256"] = base_sha
        enriched["rendered_diffs"] = rendered_diffs
        enriched["security_alerts"] = scan_upstream_security(merged_skill_text)

        merged_tokens = estimate_tokens(merged_skill_text)
        enriched["merged_token_estimate"] = merged_tokens
        if merged_tokens > max_skill_tokens:
            warn = (
                f"TOKEN_BLOAT_WARNING: `{skill_name}` merged SKILL.md is ~{merged_tokens} tokens "
                f"(exceeds soft limit {max_skill_tokens}); consider splitting details into references/."
            )
            enriched["bloat_warning"] = warn
            report.bloat_warnings.append(warn)

        candidates.append(enriched)

    # Sort by confidence desc and cap Top-N
    candidates.sort(key=lambda c: float(c.get("confidence", 0.0)), reverse=True)
    if len(candidates) > max_suggestions:
        report.suppressed_by_cap = len(candidates) - max_suggestions
        candidates = candidates[:max_suggestions]

    report.accepted = candidates
    return report
