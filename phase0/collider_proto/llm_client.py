"""Zero-dependency OpenAI/Anthropic compatible LLM gateway client with Fail-Closed privacy."""

from __future__ import annotations

import json
import os
import re
import urllib.error
import urllib.request
from dataclasses import dataclass
from typing import Any, Dict, Optional, Set


class PrivacyFailClosedError(RuntimeError):
    """Raised when a privacy_space attempts to route to a non-local or unreachable gateway."""


class GatewayError(RuntimeError):
    """Raised on HTTP or JSON schema failures from an LLM gateway."""


@dataclass
class GatewayConfig:
    name: str
    provider: str  # openai_compatible | anthropic_compatible
    base_url: str
    api_key: str
    model: str
    is_local: bool = False
    timeout_sec: int = 120
    temperature: float = 0.0

    def resolved_api_key(self) -> str:
        if self.api_key.startswith("${") and self.api_key.endswith("}"):
            env_name = self.api_key[2:-1]
            return os.environ.get(env_name, "")
        return self.api_key


def enforce_privacy_routing(
    space_id: str,
    gateway: GatewayConfig,
    privacy_spaces: Set[str],
    fail_closed: bool = True,
) -> None:
    """Hard privacy boundary: privacy_spaces MUST use is_local=True gateways."""
    if space_id in privacy_spaces and not gateway.is_local:
        msg = (
            f"ERR_PRIVACY_GATEWAY_UNAVAILABLE: Space '{space_id}' is in privacy_spaces "
            f"and cannot route to non-local gateway '{gateway.name}' ({gateway.base_url})."
        )
        if fail_closed:
            raise PrivacyFailClosedError(msg)


def _extract_json_object(raw_text: str) -> Dict[str, Any]:
    text = raw_text.strip()
    if text.startswith("```"):
        text = re.sub(r"^```(?:json)?\s*", "", text)
        text = re.sub(r"\s*```$", "", text)
    try:
        parsed = json.loads(text)
        if isinstance(parsed, dict):
            return parsed
    except json.JSONDecodeError:
        pass

    start = text.find("{")
    end = text.rfind("}")
    if start != -1 and end > start:
        parsed = json.loads(text[start : end + 1])
        if isinstance(parsed, dict):
            return parsed
    raise GatewayError(f"Model did not return a valid JSON object: {raw_text[:200]!r}")


# MAX_OUTPUT_TOKENS bounds one completion. Both prompts ask for a single JSON object
# well under this; the cap exists so a runaway generation cannot become an unbounded
# wait or an unbounded bill. The Go client uses the same number.
MAX_OUTPUT_TOKENS = 4096


def call_json_llm(
    gateway: GatewayConfig,
    system_prompt: str,
    user_payload: str,
    space_id: str = "default",
    privacy_spaces: Optional[Set[str]] = None,
    max_retries: int = 2,
) -> Dict[str, Any]:
    """Call OpenAI-compatible or Anthropic-compatible gateway and return parsed JSON."""
    enforce_privacy_routing(space_id, gateway, privacy_spaces or set(), fail_closed=True)

    api_key = gateway.resolved_api_key()
    base = gateway.base_url.rstrip("/")

    last_err: Optional[Exception] = None
    prompt_user = user_payload

    for attempt in range(max_retries + 1):
        try:
            if gateway.provider == "openai_compatible":
                url = f"{base}/chat/completions"
                body = {
                    "model": gateway.model,
                    "max_tokens": MAX_OUTPUT_TOKENS,
                    "temperature": gateway.temperature,
                    "response_format": {"type": "json_object"},
                    "messages": [
                        {"role": "system", "content": system_prompt},
                        {"role": "user", "content": prompt_user},
                    ],
                }
                headers = {
                    "Content-Type": "application/json",
                    "Authorization": f"Bearer {api_key}",
                }
                raw_resp = _post_json(url, headers, body, gateway.timeout_sec)
                content = raw_resp["choices"][0]["message"]["content"]
                return _extract_json_object(content)

            if gateway.provider == "anthropic_compatible":
                url = f"{base}/messages"
                body = {
                    "model": gateway.model,
                    "max_tokens": MAX_OUTPUT_TOKENS,
                    "temperature": gateway.temperature,
                    "system": system_prompt,
                    "messages": [{"role": "user", "content": prompt_user}],
                }
                headers = {
                    "Content-Type": "application/json",
                    "x-api-key": api_key,
                    "anthropic-version": "2023-06-01",
                }
                raw_resp = _post_json(url, headers, body, gateway.timeout_sec)
                blocks = raw_resp.get("content", [])
                text = "\n".join(
                    str(b.get("text", "")) for b in blocks if isinstance(b, dict) and b.get("type") == "text"
                )
                return _extract_json_object(text)

            raise GatewayError(f"Unsupported provider: {gateway.provider!r}")

        except (urllib.error.URLError, TimeoutError, OSError) as exc:
            if space_id in (privacy_spaces or set()):
                raise PrivacyFailClosedError(
                    f"ERR_PRIVACY_GATEWAY_UNAVAILABLE: Local gateway '{gateway.name}' unreachable: {exc}"
                ) from exc
            last_err = exc
        except (KeyError, IndexError, json.JSONDecodeError, GatewayError) as exc:
            last_err = exc
            prompt_user = (
                f"{user_payload}\n\n[FORMAT REPAIR ATTEMPT {attempt + 1}] "
                f"Previous response failed JSON validation ({exc}). Return ONLY a valid JSON object."
            )

    raise GatewayError(f"Gateway '{gateway.name}' failed after {max_retries + 1} attempts: {last_err}")


def _post_json(url: str, headers: Dict[str, str], payload: Dict[str, Any], timeout_sec: int) -> Dict[str, Any]:
    data = json.dumps(payload, ensure_ascii=False).encode("utf-8")
    req = urllib.request.Request(url, data=data, headers=headers, method="POST")
    with urllib.request.urlopen(req, timeout=timeout_sec) as resp:
        raw = resp.read().decode("utf-8")
    return json.loads(raw)
