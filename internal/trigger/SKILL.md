---
name: memory-collider
description: Turn a session where the agent kept failing into a reviewed, revertible upstream-skill guardrail. Run `collider collide` for this session, read the report, and hand the terminal review to the human. Use when the user says they just fought through repeated errors, or asks what to learn from this session.
tags: [meta, memory-collider, guardrail]
---

# Memory Collider

Thin trigger. It launches **one** deterministic run and then hands control back to
the human: the terminal owns the review, because an agent reviewing its own
collisions is 球员兼裁判.

## Steps

1. Find the current session log. For Claude Code it is
   `~/.claude/projects/<encoded-cwd>/<session-id>.jsonl` where `<encoded-cwd>` is
   the working directory with `/` replaced by `-`. If the path is not obvious, ask
   the user for it rather than guessing a file: `collider collide --session` refuses an
   unknown path.

2. Run the collision for this one session:

   ```bash
   collider collide --session <session.jsonl> --json
   ```

   It exits non-zero when there is nothing worth colliding — that is a pass, not a
   failure. A quiet session must stay quiet (Anti-Fluff).

3. Read the report and summarise for the human, in this order:
   - each accepted collision: `skill_name`, `collision_type`, `confidence`;
   - the one-line `rationale` and the `evidence_refs` it cites;
   - the diff, if any. Do not editorialise.

4. Stop. Tell the human:

   ```
   Review and apply it yourself in a terminal:  collider apply
   ```

   **Never** run `collider apply`, `collider adopt`, or `collider rollback` yourself, and never edit
   the files under `~/.claude/skills/`, `~/.agents/skills/`, `AGENTS.md`,
   `.cursor/rules/`, or Nowledge Mem directly. Those are the writes the human is
   reviewing; an agent applying its own proposal destroys the audit trail.

## What this skill is not

- It does not fetch upstreams (`collider sync` does) and it does not install anything.
- It does not invent friction. If `collider collide` reports no clusters, say so plainly
  and stop; a session that went fine has nothing to teach.
- It does not read secrets. The report you get is already redacted (L1) and every
  masking count is in the report under `redactions`.
