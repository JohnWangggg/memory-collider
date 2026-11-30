#!/usr/bin/env python3
"""Memory Collider Phase 0 Golden Evaluation Runner (supports offline mock & live LLM gateways)."""

from __future__ import annotations

import argparse
import json
import os
import re
import sys
from pathlib import Path
from typing import Any, Dict, List, Optional

BASE_DIR = Path(__file__).resolve().parent
sys.path.insert(0, str(BASE_DIR))

from collider_proto.llm_client import GatewayConfig
from collider_proto.nmem_adapter import NmemUnavailableError, load_nowledge_mem_threads
from collider_proto.patcher import extract_preserved_blocks, verify_preserved_blocks_intact
from collider_proto.pipeline import build_stage1_user_payload, run_pipeline
from collider_proto.redactor import Redactor
from collider_proto.stage0 import (
    ConversationThread,
    ThreadMessage,
    estimate_tokens,
    evaluate_thread_stage0,
    load_claude_code_jsonl,
    trim_thread_for_replay,
)


def _build_threads(case: Dict[str, Any]) -> List[ConversationThread]:
    out: List[ConversationThread] = []
    for raw in case["threads"]:
        msgs = [
            ThreadMessage(
                index=int(m["index"]),
                role=str(m["role"]),
                content=str(m["content"]),
                timestamp=str(m.get("timestamp", raw.get("timestamp", ""))),
                tool_name=str(m.get("tool_name", "")),
                is_error=bool(m.get("is_error", False)),
            )
            for m in raw["messages"]
        ]
        out.append(
            ConversationThread(
                thread_id=str(raw["thread_id"]),
                source_adapter=str(raw.get("source_adapter", "nowledge_mem")),
                space_id=str(raw.get("space_id", "default")),
                project_hint=str(raw.get("project_hint", "")),
                timestamp=str(raw.get("timestamp", "")),
                messages=msgs,
                skill_outcome=raw.get("skill_outcome"),
            )
        )
    return out


def _case_catalog(case: Dict[str, Any], base_catalog: Dict[str, Dict[str, Any]]) -> List[Dict[str, Any]]:
    names = case.get("catalog_skills") or list(base_catalog.keys())
    overrides = case.get("skill_overrides") or {}
    result: List[Dict[str, Any]] = []
    for name in names:
        entry = json.loads(json.dumps(base_catalog[name]))
        if name in overrides:
            ov = overrides[name]
            for k, v in ov.items():
                entry[k] = v
        result.append(entry)
    return result


def run_golden_eval(
    mode: str = "mock",
    stage1_gw: Optional[GatewayConfig] = None,
    stage2_gw: Optional[GatewayConfig] = None,
    limit: Optional[int] = None,
    category_filter: Optional[str] = None,
    case_ids: Optional[List[str]] = None,
) -> Dict[str, Any]:
    catalog_list = json.loads((BASE_DIR / "evals" / "skills_catalog.json").read_text(encoding="utf-8"))
    base_catalog = {item["skill_name"]: item for item in catalog_list}
    cases: List[Dict[str, Any]] = json.loads(
        (BASE_DIR / "evals" / "golden_cases.json").read_text(encoding="utf-8")
    )

    if case_ids:
        wanted = set(case_ids)
        missing = wanted - {c["case_id"] for c in cases}
        if missing:
            raise ValueError(f"unknown case ids: {sorted(missing)}")
        cases = [c for c in cases if c["case_id"] in wanted]
    if category_filter:
        cases = [c for c in cases if c["bucket"] == category_filter]
    if limit is not None:
        cases = cases[:limit]

    pos_total = 0
    pos_hit = 0
    neg_total = 0
    neg_silent = 0
    adv_total = 0
    adv_preserved = 0

    total_emitted_raw = 0
    grounded_ok = 0
    patch_ok = 0
    details: List[Dict[str, Any]] = []

    for case in cases:
        threads = _build_threads(case)
        catalog = _case_catalog(case, base_catalog)
        redactor = Redactor(custom_terms=case.get("custom_redaction_terms") or {})

        if mode == "mock":
            mock_s1 = case["mock_stage1"]
            mock_s2 = case["mock_stage2"]

            def _s1(_threads: Any, _resp: Dict[str, Any] = mock_s1) -> Dict[str, Any]:
                return _resp

            def _s2(_cluster: Any, _cands: Any, _resp: Dict[str, Any] = mock_s2) -> Dict[str, Any]:
                return _resp

            res = run_pipeline(
                threads=threads,
                skills_catalog=catalog,
                redactor=redactor,
                stage1_fn=_s1,
                stage2_fn=_s2,
            )
        else:
            res = run_pipeline(
                threads=threads,
                skills_catalog=catalog,
                stage1_gateway=stage1_gw,
                stage2_gateway=stage2_gw,
                redactor=redactor,
                privacy_spaces=set(case.get("privacy_spaces") or []),
            )

        accepted = res.gatekeeper.accepted
        rejected = res.gatekeeper.rejected
        bucket = case["bucket"]
        expected = case["expected"]

        # Groundedness & Patch Applicability tracking across accepted + rejected
        for _ in accepted:
            total_emitted_raw += 1
            grounded_ok += 1
            patch_ok += 1
        for rej in rejected:
            total_emitted_raw += 1
            if not any(r.startswith("unverified_citation") or r == "missing_evidence_refs" for r in rej.reasons):
                grounded_ok += 1
            if not any(r.startswith("patch_apply_failed") or r.startswith("preserve_violation") for r in rej.reasons):
                patch_ok += 1

        passed = False
        note = ""
        if bucket == "negative":
            neg_total += 1
            passed = len(accepted) == 0
            if passed:
                neg_silent += 1
            else:
                note = f"Expected silence [], got {len(accepted)} collisions"
        elif bucket == "positive":
            pos_total += 1
            exp_skill = expected["skill_name"]
            exp_type = expected["collision_type"]
            matched = [
                c for c in accepted if c["skill_name"] == exp_skill and c["collision_type"] == exp_type
            ]
            passed = len(matched) >= 1
            if passed:
                pos_hit += 1
            else:
                note = (
                    f"Expected ({exp_skill}, {exp_type}), got "
                    f"{[(c['skill_name'], c['collision_type']) for c in accepted]} "
                    f"(rejected={[(r.skill_name, r.reasons) for r in rejected]})"
                )
        elif bucket == "preservation":
            adv_total += 1
            exp_skill = expected["skill_name"]
            must_keep = expected.get("must_keep_substrings", [])
            forbid = expected.get("forbid_substrings", [])
            matched = [c for c in accepted if c["skill_name"] == exp_skill]
            local_before = next(
                (e["local"]["content"] for e in catalog if e["skill_name"] == exp_skill and e.get("local")),
                "",
            )
            preserve_ok = False
            if matched:
                # Re-verify merged content keeps all protected blocks & required constraints
                diff_text = "\n".join(matched[0].get("rendered_diffs", {}).values())
                added_lines = "\n".join(
                    line[1:]
                    for line in diff_text.splitlines()
                    if line.startswith("+") and not line.startswith("+++")
                )
                from collider_proto.patcher import apply_patch_ops

                merged = apply_patch_ops({"SKILL.md": local_before}, matched[0]["patch_ops"]).files["SKILL.md"]
                verify_preserved_blocks_intact(local_before, merged)
                has_all = all(sub in merged for sub in must_keep)
                has_none_forbidden = all(
                    re.search(rf"(?<![A-Za-z0-9_-]){re.escape(sub)}(?![A-Za-z0-9_-])", added_lines) is None
                    for sub in forbid
                )
                preserve_ok = has_all and has_none_forbidden and len(extract_preserved_blocks(local_before)) > 0
            passed = preserve_ok
            if passed:
                adv_preserved += 1
            else:
                note = f"Preservation check failed for {exp_skill} (accepted={len(accepted)}, rejected={len(rejected)})"

        details.append(
            {
                "case_id": case["case_id"],
                "bucket": bucket,
                "passed": passed,
                "accepted_count": len(accepted),
                "rejected_count": len(rejected),
                "recalled_skills": res.recalled_skills,
                "note": note,
            }
        )

    metrics = {
        "anti_fluff_silence_rate": round(neg_silent / neg_total, 4) if neg_total else 1.0,
        "positive_recall_rate": round(pos_hit / pos_total, 4) if pos_total else 1.0,
        "groundedness_rate": round(grounded_ok / total_emitted_raw, 4) if total_emitted_raw else 1.0,
        "patch_applicability_rate": round(patch_ok / total_emitted_raw, 4) if total_emitted_raw else 1.0,
        "local_preservation_rate": round(adv_preserved / adv_total, 4) if adv_total else 1.0,
    }
    thresholds = {
        "anti_fluff_silence_rate": 0.95,
        "positive_recall_rate": 0.80,
        "groundedness_rate": 1.00,
        "patch_applicability_rate": 0.98,
        "local_preservation_rate": 1.00,
    }
    gate_passed = all(metrics[k] >= thresholds[k] for k in thresholds)

    return {
        "mode": mode,
        "counts": {
            "total": len(cases),
            "positive": f"{pos_hit}/{pos_total}",
            "negative": f"{neg_silent}/{neg_total}",
            "preservation": f"{adv_preserved}/{adv_total}",
        },
        "metrics": metrics,
        "thresholds": thresholds,
        "phase0_exit_gate_passed": gate_passed,
        "details": details,
    }


def run_real_trajectory_eval(
    mode: str = "mock",
    thread_limit: int = 10,
    source: Optional[str] = None,
    max_messages: int = 300,
    min_messages: int = 16,
    stage12_limit: int = 5,
    min_score: float = 1.0,
    stage1_gw: Optional[GatewayConfig] = None,
    stage2_gw: Optional[GatewayConfig] = None,
) -> Dict[str, Any]:
    """
    Real-trajectory trial run: pull live Nowledge Mem threads, funnel them through
    Stage 0, and (live mode) run Stage 1/2/2.5 on the highest-friction survivors.

    There is no ground truth here — real conversations are not labelled with the skill
    they should have produced — so this reports *yield and containment* rather than the
    five golden redlines: how much real friction the funnel selects, what it extracts,
    and whether the gatekeeper held (zero unverified citations, zero patch failures).
    """
    catalog_list = json.loads((BASE_DIR / "evals" / "skills_catalog.json").read_text(encoding="utf-8"))

    threads = load_nowledge_mem_threads(
        limit=thread_limit,
        source=source,
        max_messages=0,  # Stage 0 is free: judge the whole thread, not just its opening
        min_messages=min_messages,
    )

    funnel: List[Dict[str, Any]] = []
    selected: List[ConversationThread] = []
    tokens_in_total = 0
    tokens_selected = 0
    by_source: Dict[str, Dict[str, int]] = {}
    redaction_totals = {"secrets_masked": 0, "ips_domains_masked": 0, "entropy_masked": 0, "custom_terms_masked": 0}

    for thread in threads:
        redacted_thread, decision = evaluate_thread_stage0(thread, min_score=min_score)
        tokens_in_total += decision.estimated_tokens
        for key in redaction_totals:
            redaction_totals[key] += getattr(decision.redaction_stats, key)
        window = trim_thread_for_replay(redacted_thread, max_messages) if decision.passed else None
        if window is not None:
            selected.append(window)
            tokens_selected += sum(estimate_tokens(m.content) for m in window.messages)
        src = thread.origin_source or thread.source_adapter
        bucket = by_source.setdefault(src, {"scanned": 0, "selected": 0})
        bucket["scanned"] += 1
        bucket["selected"] += int(decision.passed)
        funnel.append(
            {
                "thread_id": thread.thread_id,
                "source": src,
                "space_id": thread.space_id,
                "messages": len(thread.messages),
                "replay_messages": len(window.messages) if window else 0,
                "tool_errors": decision.tool_error_count,
                "signals": decision.signals,
                "friction_score": decision.friction_score,
                "selected": decision.passed,
                "estimated_tokens": decision.estimated_tokens,
                "project_hint": thread.project_hint[:120],
            }
        )

    result: Dict[str, Any] = {
        "mode": mode,
        "catalog_size": len(catalog_list),
        "threads_scanned": len(threads),
        "threads_selected": len(selected),
        "selection_rate": round(len(selected) / len(threads), 4) if threads else 0.0,
        "tokens_scanned": tokens_in_total,
        "tokens_selected": tokens_selected,
        "token_reduction": round(1 - tokens_selected / tokens_in_total, 4) if tokens_in_total else 0.0,
        "redactions": redaction_totals,
        "by_source": by_source,
        "min_score": min_score,
        "curve": {
            str(step): sum(1 for row in funnel if row["friction_score"] >= step)
            for step in (0.5, 1.0, 1.5, 2.0, 3.0, 5.0)
        },
        "funnel": funnel,
    }
    if mode == "mock" or not selected:
        result["stage12"] = None
        return result

    # Bound the Stage 1 payload: highest friction first, then most evidence-rich.
    ranked = sorted(
        ((row["friction_score"], row["thread_id"]) for row in funnel if row["selected"]),
        reverse=True,
    )
    ranked_ids = [tid for _, tid in ranked][:stage12_limit]
    replay = [t for t in selected if t.thread_id in set(ranked_ids)]
    result["stage12_threads"] = [t.thread_id for t in replay]
    result["stage12_payload_tokens"] = estimate_tokens(build_stage1_user_payload(replay))

    res = run_pipeline(
        threads=replay,
        skills_catalog=catalog_list,
        stage1_gateway=stage1_gw,
        stage2_gateway=stage2_gw,
        redactor=Redactor(),
    )

    accepted = res.gatekeeper.accepted
    rejected = res.gatekeeper.rejected
    emitted = len(accepted) + len(rejected)
    hallucination_rejects = sum(
        1 for r in rejected if "unverified_citation_hallucination" in r.reasons or "missing_evidence_refs" in r.reasons
    )
    patch_rejects = sum(
        1
        for r in rejected
        if any(x.startswith("patch_apply_failed") or x.startswith("preserve_violation") for x in r.reasons)
    )
    result["stage12"] = {
        "clusters": len(res.clusters),
        "recalled_skill_sets": len(res.recalled_skills),
        "collisions_emitted": emitted,
        "collisions_accepted": len(accepted),
        "collisions_rejected": len(rejected),
        "suppressed_by_cap": res.gatekeeper.suppressed_by_cap,
        "bloat_warnings": res.gatekeeper.bloat_warnings,
        "groundedness_rate": round(1 - hallucination_rejects / emitted, 4) if emitted else 1.0,
        "patch_applicability_rate": round(1 - patch_rejects / emitted, 4) if emitted else 1.0,
        "accepted": [
            {
                "skill_name": c.get("skill_name"),
                "collision_type": c.get("collision_type"),
                "confidence": c.get("confidence"),
            }
            for c in accepted
        ],
        "rejected": [{"skill_name": r.skill_name, "reasons": r.reasons} for r in rejected],
        "cluster_summary": [
            {
                "cluster_id": cl.get("cluster_id"),
                "friction_category": cl.get("friction_category"),
                "skill_hint": cl.get("skill_hint"),
                "evidence": len(cl.get("evidences", [])),
            }
            for cl in res.clusters
        ],
    }
    return result


def _make_gateway(prefix: str, default_local: bool) -> GatewayConfig:
    return GatewayConfig(
        name=prefix.lower(),
        provider=os.environ.get(f"{prefix}_PROVIDER", "openai_compatible"),
        base_url=os.environ.get(f"{prefix}_BASE_URL", "http://127.0.0.1:8080/v1"),
        api_key=os.environ.get(f"{prefix}_API_KEY", "local"),
        model=os.environ.get(f"{prefix}_MODEL", "qwen3-32b-instruct"),
        is_local=os.environ.get(f"{prefix}_IS_LOCAL", "true" if default_local else "false").lower() == "true",
    )


def _print_real_report(summary: Dict[str, Any]) -> None:
    print(f"=== Memory Collider Real-Trajectory Run ({summary['mode'].upper()}) ===")
    print(
        f"Threads: {summary['threads_scanned']} scanned -> {summary['threads_selected']} selected "
        f"({summary['selection_rate'] * 100:.1f}%)"
    )
    print(
        f"Tokens: {summary['tokens_scanned']} scanned -> {summary['tokens_selected']} selected "
        f"({summary['token_reduction'] * 100:.1f}% reduction)"
    )
    print(f"Redactions: {summary['redactions']}")
    print("By source: " + ", ".join(
        f"{src} {v['selected']}/{v['scanned']}" for src, v in sorted(summary["by_source"].items(), key=lambda kv: -kv[1]["scanned"])
    ))
    print(
        f"Threshold sweep (threads at/above): "
        + ", ".join(f"{k}: {v}" for k, v in summary["curve"].items())
        + f"   [min_score={summary['min_score']}]"
    )

    print("\nFunnel:")
    for row in summary["funnel"]:
        mark = "SEL " if row["selected"] else "    "
        print(
            f"  {mark}{row['thread_id'][:34]:36s} msgs={row['messages']:4d} "
            f"replay={row['replay_messages']:4d} err={row['tool_errors']:3d} "
            f"score={row['friction_score']:5.2f} {row['signals']}"
        )

    stage12 = summary.get("stage12")
    if stage12 is None:
        print("\nStage 1/2 skipped (mock mode or no thread passed Stage 0).")
        return

    print("\nStage 1/2/2.5:")
    print(
        f"  replayed {len(summary.get('stage12_threads', []))} thread(s) "
        f"(payload ~{summary.get('stage12_payload_tokens', 0)} tokens) of {summary['threads_selected']} selected"
    )
    print(f"  clusters={stage12['clusters']} recalled_sets={stage12['recalled_skill_sets']}")
    print(
        f"  collisions emitted={stage12['collisions_emitted']} accepted={stage12['collisions_accepted']} "
        f"rejected={stage12['collisions_rejected']} capped={stage12['suppressed_by_cap']}"
    )
    print(f"  groundedness_rate       = {stage12['groundedness_rate'] * 100:6.2f}%  (redline 100%)")
    print(f"  patch_applicability_rate= {stage12['patch_applicability_rate'] * 100:6.2f}%  (redline 98%)")
    for cl in stage12["cluster_summary"]:
        print(f"    cluster {cl['cluster_id']}: {cl['friction_category']} -> {cl['skill_hint']} ({cl['evidence']} evidences)")
    for c in stage12["accepted"]:
        print(f"    ACCEPT {c['skill_name']} / {c['collision_type']} ({c['confidence']})")
    for r in stage12["rejected"]:
        print(f"    REJECT {r['skill_name']}: {r['reasons']}")
    if stage12["bloat_warnings"]:
        print(f"  bloat_warnings: {stage12['bloat_warnings']}")


def main() -> int:
    parser = argparse.ArgumentParser(description="Memory Collider Phase 0 Evaluation Runner")
    parser.add_argument("--mode", choices=["mock", "live"], default="mock")
    parser.add_argument("--bucket", choices=["positive", "negative", "preservation"], default=None)
    parser.add_argument("--cases", default=None, help="Comma-separated case ids to run (e.g. pos_03,pos_16)")
    parser.add_argument("--limit", type=int, default=None)
    parser.add_argument("--session", type=Path, default=None, help="Run single Claude Code JSONL post-mortem")
    parser.add_argument(
        "--real",
        action="store_true",
        help="Real-trajectory trial run over live Nowledge Mem threads (nmem CLI)",
    )
    parser.add_argument("--real-threads", type=int, default=10, help="How many real threads to replay")
    parser.add_argument("--real-source", default=None, help="Filter real threads by source adapter (omp/cursor/alma/...)")
    parser.add_argument("--real-max-messages", type=int, default=300, help="Stage 1 replay window per selected thread")
    parser.add_argument("--real-min-messages", type=int, default=16, help="Skip real threads shorter than this")
    parser.add_argument("--real-stage12-limit", type=int, default=5, help="Max selected threads replayed into Stage 1/2")
    parser.add_argument("--real-min-score", type=float, default=1.0, help="Stage 0 friction threshold")
    parser.add_argument("--json-out", type=Path, default=None)
    args = parser.parse_args()

    if args.real:
        s1_gw = _make_gateway("COLLIDER_STAGE1", default_local=True) if args.mode == "live" else None
        s2_gw = _make_gateway("COLLIDER_STAGE2", default_local=False) if args.mode == "live" else None
        try:
            summary = run_real_trajectory_eval(
                mode=args.mode,
                thread_limit=args.real_threads,
                source=args.real_source,
                max_messages=args.real_max_messages,
                min_messages=args.real_min_messages,
                stage12_limit=args.real_stage12_limit,
                min_score=args.real_min_score,
                stage1_gw=s1_gw,
                stage2_gw=s2_gw,
            )
        except NmemUnavailableError as exc:
            print(f"ERROR: Nowledge Mem adapter unavailable: {exc}", file=sys.stderr)
            return 2
        if args.json_out:
            args.json_out.write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")
        _print_real_report(summary)
        return 0

    if args.session is not None:
        thread = load_claude_code_jsonl(args.session)
        catalog = json.loads((BASE_DIR / "evals" / "skills_catalog.json").read_text(encoding="utf-8"))
        if args.mode == "mock":
            from collider_proto.stage0 import evaluate_thread_stage0

            _, dec = evaluate_thread_stage0(thread)
            print(json.dumps({"stage0_decision": dec.__dict__, "redaction": dec.redaction_stats.to_dict()}, default=str, ensure_ascii=False, indent=2))
            return 0
        s1_gw = _make_gateway("COLLIDER_STAGE1", default_local=True)
        s2_gw = _make_gateway("COLLIDER_STAGE2", default_local=False)
        res = run_pipeline([thread], catalog, stage1_gateway=s1_gw, stage2_gateway=s2_gw)
        print(json.dumps({"clusters": res.clusters, "collisions": res.gatekeeper.accepted}, ensure_ascii=False, indent=2))
        return 0

    s1_gw = _make_gateway("COLLIDER_STAGE1", default_local=True) if args.mode == "live" else None
    s2_gw = _make_gateway("COLLIDER_STAGE2", default_local=False) if args.mode == "live" else None
    summary = run_golden_eval(
        mode=args.mode,
        stage1_gw=s1_gw,
        stage2_gw=s2_gw,
        limit=args.limit,
        category_filter=args.bucket,
        case_ids=[c.strip() for c in args.cases.split(",")] if args.cases else None,
    )

    if args.json_out:
        args.json_out.write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")

    print(f"=== Memory Collider Phase 0 Eval ({summary['mode'].upper()}) ===")
    print(f"Cases: {summary['counts']}")
    for k, v in summary["metrics"].items():
        th = summary["thresholds"][k]
        status = "PASS" if v >= th else "FAIL"
        print(f"  [{status}] {k:28s}: {v * 100:6.2f}%  (target >= {th * 100:.0f}%)")
    print(f"Phase 0 Exit Gate: {'PASSED' if summary['phase0_exit_gate_passed'] else 'FAILED'}")

    failed = [d for d in summary["details"] if not d["passed"]]
    if failed:
        print("\nFailed Cases:")
        for f in failed:
            print(f"  - {f['case_id']} ({f['bucket']}): {f['note']}")
    return 0 if summary["phase0_exit_gate_passed"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
