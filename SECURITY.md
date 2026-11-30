# Security Policy

## Reporting a vulnerability

Please report vulnerabilities through **GitHub private vulnerability reporting**
(the "Security" tab → "Report a vulnerability" on the repository page). Do not
open a public issue for anything that could expose user conversation data,
credentials, or a way to bypass the scanning/privacy gates described below.

We aim to acknowledge reports within a few days. There is no bug bounty; this
is a small open-source project.

## Memory Collider's own security model

Memory Collider sits between two untrusted inputs — upstream skill repositories and
your own coding-agent session traces — and a write path that touches your local
skill files. The project treats both directions as attack surfaces:

**Upstream content is attacker-controlled input.** Every synced skill passes a
static security scan (`internal/upstream/scan.go`) *before any model reads it*:
hidden Unicode, pipe-to-shell patterns (`curl … | sh`), secret exfiltration,
prompt-injection phrases, and privilege escalation are **blocking** findings —
they cannot be approved away by configuration; the escape hatch is removing the
subscription. Executable scripts in a skill additionally require explicit
`upstreams[].security.allow_scripts` approval or compilation is refused.

**Conversation privacy is fail-closed.** Before any text leaves the machine it
passes layered redaction: L1 built-in masking of common secret prefixes
(`sk-`, `ghp_`, `AKIA`, JWT/Bearer, PEM keys, credentialed DB URIs), internal
IPs/domains, and high-entropy strings — this layer cannot be disabled; L2 custom
per-space dictionaries (`redaction.yaml`). Spaces listed in `privacy_spaces`
are locked to local models: if the local route is unavailable the run **fails**
rather than degrading to a remote gateway. New project directories must be
explicitly confirmed as `local` or `remote` before a run that would actually
egress. `collider collide --inspect-redaction` shows exactly what would be sent, and
`--stage1-only` / `--from-stage1` let a human audit the redacted payload before
paying for Stage 2. Runtime logs never contain conversation text or request
bodies; the single exception is the explicit `--debug-unsafe` flag, which warns
first and dumps only redacted bodies to stderr.

**No secrets in config or on disk carelessly.** Config stores `${ENV_VAR}`
references only, expanded in memory — never plaintext keys. `~/.memory-collider/` is
created 0700 with 0600 files; state and target writes are atomic
(temp-file-then-rename via `internal/paths`) so an interrupted write never
leaves a half-written rule file or silently drops privacy decisions (a corrupt
`known_projects.json` is an error, not a fresh start). Team-contribution PRs
carry only the abstract rule — evidence excerpts, thread ids, project names,
and space ids cause the contribution to be **refused**, not scrubbed.

If you find a way around any of these — a scan bypass, a redaction leak, a
write path that ignores approvals — that is a security bug; please report it
privately as described above.
