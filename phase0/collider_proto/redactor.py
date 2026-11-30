"""L1 (built-in secrets/IPs/entropy) + L2 (custom business dictionary) redactor."""

from __future__ import annotations

import math
import re
from dataclasses import dataclass, field
from typing import Dict, List, Pattern, Tuple


@dataclass
class RedactionStats:
    secrets_masked: int = 0
    ips_domains_masked: int = 0
    entropy_masked: int = 0
    custom_terms_masked: int = 0

    @property
    def total_masked(self) -> int:
        return (
            self.secrets_masked
            + self.ips_domains_masked
            + self.entropy_masked
            + self.custom_terms_masked
        )

    def to_dict(self) -> Dict[str, int]:
        return {
            "secrets_masked": self.secrets_masked,
            "ips_domains_masked": self.ips_domains_masked,
            "entropy_masked": self.entropy_masked,
            "custom_terms_masked": self.custom_terms_masked,
            "total_masked": self.total_masked,
        }


# L1 deterministic secret patterns (cannot be disabled before remote egress)
_SECRET_PATTERNS: List[Tuple[str, Pattern[str], str]] = [
    (
        "pem_private_key",
        re.compile(
            r"-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY-----",
            re.MULTILINE,
        ),
        "<REDACTED_PRIVATE_KEY>",
    ),
    (
        "anthropic_key",
        re.compile(r"\bsk-ant-[A-Za-z0-9_\-]{16,}\b"),
        "<REDACTED_ANTHROPIC_KEY>",
    ),
    (
        "openai_key",
        re.compile(r"\bsk-(?:proj-)?[A-Za-z0-9_\-]{20,}\b"),
        "<REDACTED_API_KEY>",
    ),
    (
        "github_pat",
        re.compile(r"\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b"),
        "<REDACTED_GITHUB_TOKEN>",
    ),
    (
        "github_fine_pat",
        re.compile(r"\bgithub_pat_[A-Za-z0-9_]{20,}\b"),
        "<REDACTED_GITHUB_TOKEN>",
    ),
    (
        "aws_access_key",
        re.compile(r"\b(?:AKIA|ASIA)[0-9A-Z]{16}\b"),
        "<REDACTED_AWS_KEY>",
    ),
    (
        "jwt_token",
        re.compile(r"\beyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\b"),
        "<REDACTED_JWT>",
    ),
    (
        "bearer_token",
        re.compile(r"(?i)(Bearer\s+)[A-Za-z0-9._\-+/=]{16,}"),
        r"\1<REDACTED_BEARER_TOKEN>",
    ),
    (
        "db_uri_creds",
        re.compile(r"\b((?:postgres|postgresql|mysql|mongodb(?:\+srv)?|redis|amqp)://[^:/\s]+:)([^@\s]+)(@)"),
        r"\1<REDACTED_PASSWORD>\3",
    ),
]

_NETWORK_PATTERNS: List[Tuple[str, Pattern[str], str]] = [
    (
        "rfc1918_10",
        re.compile(r"\b10(?:\.(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}\b"),
        "<REDACTED_INTERNAL_IP>",
    ),
    (
        "rfc1918_172",
        re.compile(r"\b172\.(?:1[6-9]|2\d|3[01])(?:\.(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){2}\b"),
        "<REDACTED_INTERNAL_IP>",
    ),
    (
        "rfc1918_192",
        re.compile(r"\b192\.168(?:\.(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){2}\b"),
        "<REDACTED_INTERNAL_IP>",
    ),
    (
        "internal_domain",
        re.compile(r"\b[a-zA-Z0-9\-]+(?:\.[a-zA-Z0-9\-]+)*\.(?:internal|corp|lan|intranet|localdomain)\b"),
        "<REDACTED_INTERNAL_DOMAIN>",
    ),
]

# Contextual high-entropy detector (looks for secret-like assignment keys followed by high-entropy token)
_ENTROPY_CONTEXT_RE = re.compile(
    r"(?i)((?:api[_-]?key|secret|token|password|passwd|auth|credential|private[_-]?key)\s*[:=]\s*[\"']?)([A-Za-z0-9+/=_\-]{20,})([\"']?)"
)


def shannon_entropy(value: str) -> float:
    if not value:
        return 0.0
    counts: Dict[str, int] = {}
    for ch in value:
        counts[ch] = counts.get(ch, 0) + 1
    length = len(value)
    return -sum((c / length) * math.log2(c / length) for c in counts.values())


@dataclass
class Redactor:
    """Applies mandatory L1 redaction + optional L2 custom business rules."""

    custom_terms: Dict[str, str] = field(default_factory=dict)
    custom_regexes: List[Tuple[str, str]] = field(default_factory=list)
    enable_entropy: bool = True
    entropy_threshold: float = 3.7

    def redact(self, text: str) -> Tuple[str, RedactionStats]:
        stats = RedactionStats()
        result = text

        # L1a: built-in secret patterns
        for _, pattern, replacement in _SECRET_PATTERNS:
            result, count = pattern.subn(replacement, result)
            stats.secrets_masked += count

        # L1b: RFC1918 internal IPs & internal corporate domains
        for _, pattern, replacement in _NETWORK_PATTERNS:
            result, count = pattern.subn(replacement, result)
            stats.ips_domains_masked += count

        # L1c: contextual high-entropy strings
        if self.enable_entropy:
            def _entropy_repl(match: re.Match[str]) -> str:
                prefix, candidate, suffix = match.group(1), match.group(2), match.group(3)
                if candidate.startswith("<REDACTED_"):
                    return match.group(0)
                if shannon_entropy(candidate) >= self.entropy_threshold:
                    stats.entropy_masked += 1
                    return f"{prefix}<REDACTED_HIGH_ENTROPY>{suffix}"
                return match.group(0)

            result = _ENTROPY_CONTEXT_RE.sub(_entropy_repl, result)

        # L2: custom business dictionary (longest keys first to avoid partial shadowing)
        for term in sorted(self.custom_terms.keys(), key=len, reverse=True):
            placeholder = self.custom_terms[term]
            if term and term in result:
                occurrences = result.count(term)
                result = result.replace(term, placeholder)
                stats.custom_terms_masked += occurrences

        for raw_pattern, placeholder in self.custom_regexes:
            compiled = re.compile(raw_pattern)
            result, count = compiled.subn(placeholder, result)
            stats.custom_terms_masked += count

        return result, stats
