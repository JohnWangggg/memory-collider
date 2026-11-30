"""Line-number-free deterministic patch_ops engine + preserve guard + unified diff renderer."""

from __future__ import annotations

import difflib
import hashlib
import re
from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional, Tuple


PRESERVE_START = "<!-- memory-collider:preserve:start -->"
PRESERVE_END = "<!-- memory-collider:preserve:end -->"
SKILL_NAME_RE = re.compile(r"^[a-z0-9]+(?:-[a-z0-9]+)*$")
HEADING_RE = re.compile(r"^(#{1,6})\s+(.+?)\s*$")
FRONTMATTER_RE = re.compile(r"\A---\n([\s\S]*?)\n---\n?", re.MULTILINE)


class PatchError(Exception):
    """Raised when a patch_op cannot be safely or uniquely applied."""


class PreserveViolationError(PatchError):
    """Raised when a patch attempts to modify or remove a protected region."""


@dataclass
class PatchResult:
    files: Dict[str, str]
    diffs: Dict[str, str]
    warnings: List[str] = field(default_factory=list)


def sha256_text(text: str) -> str:
    return "sha256:" + hashlib.sha256(text.encode("utf-8")).hexdigest()


def extract_preserved_blocks(text: str) -> List[str]:
    """Return every verbatim protected block enclosed by memory-collider:preserve markers."""
    pattern = re.compile(
        re.escape(PRESERVE_START) + r"[\s\S]*?" + re.escape(PRESERVE_END),
        re.MULTILINE,
    )
    return pattern.findall(text)


def verify_preserved_blocks_intact(before: str, after: str) -> None:
    before_blocks = extract_preserved_blocks(before)
    if not before_blocks:
        return
    after_blocks = extract_preserved_blocks(after)
    for blk in before_blocks:
        if blk not in after_blocks:
            raise PreserveViolationError(
                "Patch violated protected block (<!-- memory-collider:preserve:start/end -->)."
            )


def parse_frontmatter(text: str) -> Tuple[Dict[str, str], str]:
    """Parse minimal YAML key: value frontmatter without third-party dependencies."""
    m = FRONTMATTER_RE.match(text)
    if not m:
        return {}, text
    raw_yaml = m.group(1)
    body = text[m.end() :]
    meta: Dict[str, str] = {}
    for line in raw_yaml.splitlines():
        stripped = line.strip()
        if not stripped or stripped.startswith("#"):
            continue
        if ":" in stripped:
            k, v = stripped.split(":", 1)
            val = v.strip()
            if (val.startswith('"') and val.endswith('"')) or (
                val.startswith("'") and val.endswith("'")
            ):
                val = val[1:-1]
            meta[k.strip()] = val
    return meta, body


def validate_skill_frontmatter(text: str) -> List[str]:
    """Validate Agent Skills (agentskills.io) mandatory SKILL.md frontmatter fields."""
    errors: List[str] = []
    meta, _ = parse_frontmatter(text)
    if not meta:
        return ["Missing YAML frontmatter block (`--- ... ---`)."]

    name = meta.get("name", "")
    if not name:
        errors.append("Frontmatter missing required field `name`.")
    elif len(name) > 64 or not SKILL_NAME_RE.match(name):
        errors.append(f"Invalid frontmatter `name`: {name!r} (must be 1-64 lowercase kebab-case).")

    desc = meta.get("description", "")
    if not desc:
        errors.append("Frontmatter missing required field `description`.")
    elif len(desc) > 1024:
        errors.append(f"Frontmatter `description` exceeds 1024 chars ({len(desc)}).")

    return errors


def _yaml_quote(value: str) -> str:
    escaped = value.replace("\\", "\\\\").replace('"', '\\"')
    return f'"{escaped}"'


def _find_section_bounds(lines: List[str], heading: str) -> Tuple[int, int]:
    """Return (heading_line_idx, section_end_idx_exclusive) for exact Markdown heading."""
    target = heading.strip()
    target_match = HEADING_RE.match(target)
    target_level = len(target_match.group(1)) if target_match else None

    start_idx = -1
    for i, line in enumerate(lines):
        if line.strip() == target:
            if start_idx != -1:
                raise PatchError(f"Ambiguous section heading {heading!r}: matched multiple times.")
            start_idx = i

    if start_idx == -1:
        raise PatchError(f"Section heading not found: {heading!r}")

    if target_level is None:
        m = HEADING_RE.match(lines[start_idx].strip())
        target_level = len(m.group(1)) if m else 2

    end_idx = len(lines)
    for j in range(start_idx + 1, len(lines)):
        m = HEADING_RE.match(lines[j].strip())
        if m and len(m.group(1)) <= target_level:
            end_idx = j
            break

    return start_idx, end_idx


def _apply_single_op(files: Dict[str, str], op: Dict[str, Any]) -> None:
    kind = op.get("op")
    filename = str(op.get("file", "SKILL.md"))

    if kind == "create_file":
        if filename in files and files[filename].strip():
            raise PatchError(f"create_file target already exists: {filename}")
        content = str(op.get("content", ""))
        if not content.strip():
            raise PatchError("create_file content must be non-empty.")
        files[filename] = content if content.endswith("\n") else content + "\n"
        return

    if filename not in files:
        raise PatchError(f"Target file does not exist for {kind}: {filename}")

    original = files[filename]

    if kind == "update_frontmatter":
        updates = op.get("updates")
        if not isinstance(updates, dict) or not updates:
            raise PatchError("update_frontmatter requires a non-empty `updates` object.")
        m = FRONTMATTER_RE.match(original)
        if not m:
            raise PatchError("Target file has no YAML frontmatter to update.")
        fm_lines = m.group(1).splitlines()
        body = original[m.end() :]
        remaining = dict(updates)
        new_fm_lines: List[str] = []
        for line in fm_lines:
            stripped = line.strip()
            if ":" in stripped and not stripped.startswith("#"):
                k = stripped.split(":", 1)[0].strip()
                if k in remaining:
                    new_fm_lines.append(f"{k}: {_yaml_quote(str(remaining.pop(k)))}")
                    continue
            new_fm_lines.append(line)
        for k, v in remaining.items():
            new_fm_lines.append(f"{k}: {_yaml_quote(str(v))}")
        updated = "---\n" + "\n".join(new_fm_lines) + "\n---\n" + body
        verify_preserved_blocks_intact(original, updated)
        files[filename] = updated
        return

    if kind in {"append_to_section", "prepend_to_section"}:
        heading = str(op.get("section_heading", "")).strip()
        addition = str(op.get("content", ""))
        if not heading or not addition.strip():
            raise PatchError(f"{kind} requires `section_heading` and non-empty `content`.")
        lines = original.splitlines()
        start_idx, end_idx = _find_section_bounds(lines, heading)
        add_lines = addition.strip("\n").splitlines()
        if kind == "append_to_section":
            insert_at = end_idx
            while insert_at > start_idx + 1 and lines[insert_at - 1].strip() == "":
                insert_at -= 1
            new_lines = lines[:insert_at] + [""] + add_lines + lines[insert_at:]
        else:
            insert_at = start_idx + 1
            new_lines = lines[:insert_at] + [""] + add_lines + lines[insert_at:]
        updated = "\n".join(new_lines).rstrip("\n") + "\n"
        verify_preserved_blocks_intact(original, updated)
        files[filename] = updated
        return

    if kind == "insert_section_after":
        after_heading = str(op.get("after_heading", "")).strip()
        new_heading = str(op.get("heading", "")).strip()
        content = str(op.get("content", "")).strip("\n")
        if not after_heading or not new_heading or not content.strip():
            raise PatchError("insert_section_after requires `after_heading`, `heading`, and `content`.")
        lines = original.splitlines()
        _, end_idx = _find_section_bounds(lines, after_heading)
        block = ["", new_heading, ""] + content.splitlines()
        new_lines = lines[:end_idx] + block + lines[end_idx:]
        updated = "\n".join(new_lines).rstrip("\n") + "\n"
        verify_preserved_blocks_intact(original, updated)
        files[filename] = updated
        return

    if kind in {"replace_block", "delete_block"}:
        search = str(op.get("search", ""))
        if not search.strip():
            raise PatchError(f"{kind} requires non-empty `search` anchor.")
        occurrences = original.count(search)
        if occurrences == 0:
            raise PatchError(f"{kind} `search` anchor not found in {filename}.")
        if occurrences > 1:
            raise PatchError(f"{kind} `search` anchor matched {occurrences} times (must be unique).")
        replacement = "" if kind == "delete_block" else str(op.get("replace", ""))
        updated = original.replace(search, replacement, 1)
        verify_preserved_blocks_intact(original, updated)
        files[filename] = updated
        return

    raise PatchError(f"Unsupported patch_op: {kind!r}")


def apply_patch_ops(
    initial_files: Dict[str, str],
    patch_ops: List[Dict[str, Any]],
    expected_base_sha256: Optional[str] = None,
) -> PatchResult:
    """Apply patch_ops deterministically in memory, validate, and render real unified diffs."""
    if not patch_ops:
        raise PatchError("patch_ops must not be empty.")

    if expected_base_sha256 and "SKILL.md" in initial_files:
        actual = sha256_text(initial_files["SKILL.md"])
        if actual != expected_base_sha256:
            raise PatchError(
                f"Optimistic lock failed: SKILL.md changed ({actual} != {expected_base_sha256})."
            )

    working = dict(initial_files)
    for op in patch_ops:
        _apply_single_op(working, op)

    # Validate SKILL.md frontmatter if present
    if "SKILL.md" in working:
        fm_errors = validate_skill_frontmatter(working["SKILL.md"])
        if fm_errors:
            raise PatchError("Invalid SKILL.md frontmatter after patch: " + "; ".join(fm_errors))

    diffs: Dict[str, str] = {}
    all_names = sorted(set(initial_files.keys()) | set(working.keys()))
    for fname in all_names:
        before = initial_files.get(fname, "")
        after = working.get(fname, "")
        if before == after:
            continue
        diff_lines = difflib.unified_diff(
            before.splitlines(keepends=True),
            after.splitlines(keepends=True),
            fromfile=f"a/{fname}",
            tofile=f"b/{fname}",
            n=3,
        )
        diffs[fname] = "".join(diff_lines)

    if not diffs:
        raise PatchError("patch_ops produced no effective file change.")

    return PatchResult(files=working, diffs=diffs)
