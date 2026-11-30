"""Stage 1.5 Top-K skill recall router (zero-LLM BM25 + tag/bilingual matching)."""

from __future__ import annotations

import math
import re
from dataclasses import dataclass
from typing import Any, Dict, List, Sequence, Tuple


_ASCII_TOKEN_RE = re.compile(r"[a-zA-Z0-9_+#.\-]+")
_CJK_RUN_RE = re.compile(r"[\u4e00-\u9fff]+")


def tokenize_bilingual(text: str) -> List[str]:
    """Tokenize English identifiers/words + Chinese unigrams & bigrams for recall."""
    tokens: List[str] = []
    lowered = text.lower()

    for m in _ASCII_TOKEN_RE.finditer(lowered):
        tok = m.group(0).strip("._-")
        if len(tok) >= 2:
            tokens.append(tok)
            if "-" in tok:
                tokens.extend(p for p in tok.split("-") if len(p) >= 2)
            if "_" in tok:
                tokens.extend(p for p in tok.split("_") if len(p) >= 2)

    for m in _CJK_RUN_RE.finditer(lowered):
        run = m.group(0)
        for i in range(len(run)):
            tokens.append(run[i])
            if i + 1 < len(run):
                tokens.append(run[i : i + 2])

    return tokens


@dataclass
class RankedSkill:
    skill_name: str
    score: float
    entry: Dict[str, Any]


def recall_top_k_skills(
    cluster: Dict[str, Any],
    catalog: Sequence[Dict[str, Any]],
    top_k: int = 3,
    min_score: float = 0.05,
) -> List[RankedSkill]:
    """BM25 + explicit tech-stack tag boost over skill frontmatter/tags/headings."""
    if not catalog:
        return []

    query_parts = [
        str(cluster.get("summary", "")),
        str(cluster.get("friction_category", "")),
        " ".join(str(t) for t in cluster.get("tech_stack", [])),
    ]
    for ev in cluster.get("evidences", []):
        query_parts.append(str(ev.get("verbatim_quote", "")))
    query_tokens = tokenize_bilingual(" ".join(query_parts))
    if not query_tokens:
        return []

    docs_tokens: List[List[str]] = []
    for entry in catalog:
        upstream = entry.get("upstream") or {}
        local = entry.get("local") or {}
        doc_text = " ".join(
            [
                str(entry.get("skill_name", "")),
                " ".join(str(t) for t in entry.get("tags", [])),
                str(upstream.get("description", "")),
                str(local.get("description", "")),
                str(upstream.get("content", ""))[:1200],
                str(local.get("content", ""))[:1200],
            ]
        )
        docs_tokens.append(tokenize_bilingual(doc_text))

    n_docs = len(docs_tokens)
    avgdl = sum(len(d) for d in docs_tokens) / max(1, n_docs)

    # Document frequency
    df: Dict[str, int] = {}
    for doc in docs_tokens:
        for tok in set(doc):
            df[tok] = df.get(tok, 0) + 1

    k1 = 1.5
    b = 0.75
    cluster_tags = {str(t).lower() for t in cluster.get("tech_stack", [])}
    category = str(cluster.get("friction_category", "")).lower()

    ranked: List[RankedSkill] = []
    for entry, doc in zip(catalog, docs_tokens):
        tf: Dict[str, int] = {}
        for tok in doc:
            tf[tok] = tf.get(tok, 0) + 1

        dl = len(doc)
        bm25 = 0.0
        for q in set(query_tokens):
            freq = tf.get(q, 0)
            if freq == 0:
                continue
            idf = math.log(1.0 + (n_docs - df.get(q, 0) + 0.5) / (df.get(q, 0) + 0.5))
            denom = freq + k1 * (1.0 - b + b * dl / max(1.0, avgdl))
            bm25 += idf * (freq * (k1 + 1.0)) / denom

        # Boost exact tech stack / category tag overlap
        entry_tags = {str(t).lower() for t in entry.get("tags", [])}
        tag_overlap = len(cluster_tags & entry_tags)
        cat_boost = 1.5 if category and category in entry_tags else 0.0
        total_score = bm25 + tag_overlap * 2.0 + cat_boost

        if total_score >= min_score:
            ranked.append(
                RankedSkill(
                    skill_name=str(entry.get("skill_name", "")),
                    score=round(total_score, 4),
                    entry=entry,
                )
            )

    ranked.sort(key=lambda r: r.score, reverse=True)
    return ranked[:top_k]
