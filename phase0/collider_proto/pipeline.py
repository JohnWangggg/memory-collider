"""End-to-end Phase 0 collision pipeline (Stage 0 -> 1 -> 1.5 -> 2 -> 2.5)."""

from __future__ import annotations

import json
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Callable, Dict, List, Optional, Sequence, Set

from .gatekeeper import GatekeeperReport, verify_and_filter_collisions
from .llm_client import GatewayConfig, call_json_llm
from .redactor import Redactor
from .router import recall_top_k_skills
from .stage0 import ConversationThread, Stage0Decision, evaluate_thread_stage0


PROMPTS_DIR = Path(__file__).resolve().parent.parent / "prompts"


@dataclass
class PipelineResult:
    stage0_decisions: List[Stage0Decision]
    clusters: List[Dict[str, Any]]
    recalled_skills: Dict[str, List[str]]
    gatekeeper: GatekeeperReport


def load_prompt(filename: str) -> str:
    return (PROMPTS_DIR / filename).read_text(encoding="utf-8")


def build_stage1_user_payload(threads: Sequence[ConversationThread]) -> str:
    serialized = []
    for th in threads:
        serialized.append(
            {
                "thread_id": th.thread_id,
                "source_adapter": th.source_adapter,
                "space_id": th.space_id,
                "project_hint": th.project_hint,
                "timestamp": th.timestamp,
                "skill_outcome": th.skill_outcome,
                "messages": [
                    {
                        "index": m.index,
                        "role": m.role,
                        "tool_name": m.tool_name,
                        "is_error": m.is_error,
                        "content": m.content,
                    }
                    for m in th.messages
                ],
            }
        )
    return json.dumps({"threads": serialized}, ensure_ascii=False, indent=2)


def build_stage2_user_payload(
    cluster: Dict[str, Any],
    candidate_skills: Sequence[Dict[str, Any]],
) -> str:
    packages = []
    for entry in candidate_skills:
        packages.append(
            {
                "skill_name": entry.get("skill_name"),
                "target_scope": entry.get("scope", "global"),
                "now_mem_skill_id": entry.get("now_mem_skill_id"),
                "base_skill": entry.get("base"),
                "upstream_skill": entry.get("upstream"),
                "local_skill": entry.get("local"),
            }
        )
    return json.dumps(
        {
            "friction_cluster": cluster,
            "candidate_skills": packages,
        },
        ensure_ascii=False,
        indent=2,
    )


def run_pipeline(
    threads: Sequence[ConversationThread],
    skills_catalog: Sequence[Dict[str, Any]],
    stage1_gateway: Optional[GatewayConfig] = None,
    stage2_gateway: Optional[GatewayConfig] = None,
    redactor: Optional[Redactor] = None,
    privacy_spaces: Optional[Set[str]] = None,
    top_k: int = 3,
    min_confidence: float = 0.75,
    max_suggestions: int = 8,
    stage1_fn: Optional[Callable[[Sequence[ConversationThread]], Dict[str, Any]]] = None,
    stage2_fn: Optional[Callable[[Dict[str, Any], Sequence[Dict[str, Any]]], Dict[str, Any]]] = None,
    stage0_min_score: float = 1.0,
) -> PipelineResult:
    """
    Execute the complete 5-stage funnel with strict per-space isolation.
    Supports either live gateways or injected stage1_fn / stage2_fn for offline evaluation.
    """
    p_spaces = privacy_spaces or set()
    stage1_prompt = load_prompt("stage1_extractor.md")
    stage2_prompt = load_prompt("stage2_collider.md")

    # Stage 0: Deterministic heuristic pre-filter + L1/L2 redaction
    stage0_decisions: List[Stage0Decision] = []
    by_space: Dict[str, List[ConversationThread]] = {}
    for th in threads:
        redacted_th, dec = evaluate_thread_stage0(th, redactor=redactor, min_score=stage0_min_score)
        stage0_decisions.append(dec)
        if dec.passed:
            by_space.setdefault(redacted_th.space_id, []).append(redacted_th)

    # Stage 1: Per-space isolated friction extraction & clustering
    all_clusters: List[Dict[str, Any]] = []
    for space_id, space_threads in by_space.items():
        if stage1_fn is not None:
            resp = stage1_fn(space_threads)
        else:
            if stage1_gateway is None:
                raise ValueError("stage1_gateway is required when stage1_fn is not provided.")
            payload = build_stage1_user_payload(space_threads)
            resp = call_json_llm(
                gateway=stage1_gateway,
                system_prompt=stage1_prompt,
                user_payload=payload,
                space_id=space_id,
                privacy_spaces=p_spaces,
            )
        for cl in resp.get("clusters", []):
            cl.setdefault("space_id", space_id)
            all_clusters.append(cl)

    # Stage 1.5 & Stage 2: Top-K recall -> Focused four-input collision
    recalled_skills: Dict[str, List[str]] = {}
    raw_collisions: List[Dict[str, Any]] = []

    for cl in all_clusters:
        cid = str(cl.get("cluster_id", "fc_unknown"))
        space_id = str(cl.get("space_id", "default"))
        ranked = recall_top_k_skills(cl, skills_catalog, top_k=top_k)
        recalled_skills[cid] = [r.skill_name for r in ranked]
        if not ranked:
            continue

        candidate_entries = [r.entry for r in ranked]
        if stage2_fn is not None:
            resp2 = stage2_fn(cl, candidate_entries)
        else:
            if stage2_gateway is None:
                raise ValueError("stage2_gateway is required when stage2_fn is not provided.")
            payload2 = build_stage2_user_payload(cl, candidate_entries)
            resp2 = call_json_llm(
                gateway=stage2_gateway,
                system_prompt=stage2_prompt,
                user_payload=payload2,
                space_id=space_id,
                privacy_spaces=p_spaces,
            )
        raw_collisions.extend(resp2.get("collisions", []))

    # Stage 2.5: Deterministic gatekeeper
    local_map: Dict[str, Optional[Dict[str, Any]]] = {
        str(entry["skill_name"]): entry.get("local") for entry in skills_catalog
    }
    gk = verify_and_filter_collisions(
        raw_collisions=raw_collisions,
        clusters=all_clusters,
        local_skills_by_name=local_map,
        min_confidence=min_confidence,
        max_suggestions=max_suggestions,
    )

    return PipelineResult(
        stage0_decisions=stage0_decisions,
        clusters=all_clusters,
        recalled_skills=recalled_skills,
        gatekeeper=gk,
    )
