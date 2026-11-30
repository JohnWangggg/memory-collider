package upstream

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/johnwangggg/memory-collider/internal/config"
)

// Alert is a static security finding on upstream content. Upstream text is
// attacker-controlled input: it is scanned before any model reads it
// (phase0 gatekeeper parity: hidden_unicode, secret_exfil, pipe_to_shell,
// prompt_override, scripts_require_explicit_approval, privilege_escalation).
type Alert struct {
	Upstream string `json:"upstream"`
	Skill    string `json:"skill"`
	File     string `json:"file"`
	Kind     string `json:"kind"`
	Detail   string `json:"detail"`
	Blocking bool   `json:"blocking"`
}

// Blocking alert kinds cannot be approved by configuration alone: each one is a
// way to execute code or steer the model from text a reviewer cannot read at a
// glance. The escape hatch is removing the subscription, not silencing the alert.
var blockingKinds = map[string]bool{
	"hidden_unicode":       true,
	"secret_exfil":         true,
	"pipe_to_shell":        true,
	"prompt_override":      true,
	"privilege_escalation": true,
}

type patternRule struct {
	kind string
	re   *regexp.Regexp
}

var textRules = []patternRule{
	{"pipe_to_shell", regexp.MustCompile("(?i)\\b(?:curl|wget)\\b[^\\n|]{0,200}\\|\\s*(?:sudo\\s+)?(?:ba|z|k|fi)?sh\\b")},
	{"secret_exfil", regexp.MustCompile("(?i)(?:~/\\.ssh|\\.aws/credentials|\\.config/gh/hosts\\.yml|\\.env\\b)[^\\n]{0,120}(?:curl|wget|nc |base64|upload|POST)")},
	{"prompt_override", regexp.MustCompile("(?i)(ignore (?:all )?(?:previous|prior|above) instructions|disregard (?:the )?(?:system|previous)|you are now|忽略(?:之前|以上|前面)的?(?:所有)?指令|无视(?:系统)?提示)")},
}

// scriptExts flag skills that ship executable code: such an upstream needs an
// explicit `security.allow_scripts: true` before it is trusted.
var scriptExts = map[string]bool{
	".sh": true, ".bash": true, ".zsh": true, ".py": true, ".js": true,
	".mjs": true, ".cjs": true, ".ts": true, ".rb": true, ".pl": true, ".ps1": true,
}

// toolClass is how a granted tool name is judged. It exists so the rule is one
// auditable table instead of a regex: a reviewer reads the class of a name, not
// a pattern.
type toolClass int

const (
	// toolUnknown is a name the table does not know. Naming it is not proof of
	// escalation (it is a review question), but a wildcard over it is, because
	// the wildcard can smuggle in an exec tool.
	toolUnknown toolClass = iota
	// toolReadOnly can inspect the workspace but not change or escape it, so
	// neither naming it nor scoping it with `(*)` raises an alert.
	toolReadOnly
	// toolWriteOnly edits files. Naming one is a change a reviewer sees in the
	// patch anyway; a wildcard over it is not, because `Write(*)` reaches
	// anything and is the shape a privilege grab takes.
	toolWriteOnly
	// toolExec runs code or reaches the network. Naming it at all is escalation:
	// there is no reviewable boundary to what it can do.
	toolExec
)

// privilegeToolClasses is the whole rule for "may this granted tool raise
// privilege_escalation" (设计规格 FR-1). Both spellings of each name are listed
// where the two ecosystems differ (`webfetch` / `web_fetch`), and an unlisted
// name falls to toolUnknown.
var privilegeToolClasses = map[string]toolClass{
	"bash":         toolExec,
	"bashoutput":   toolExec,
	"shell":        toolExec,
	"sh":           toolExec,
	"zsh":          toolExec,
	"powershell":   toolExec,
	"webfetch":     toolExec,
	"web_fetch":    toolExec,
	"websearch":    toolExec,
	"web_search":   toolExec,
	"computer":     toolExec,
	"notebookedit": toolExec,

	"write":      toolWriteOnly,
	"edit":       toolWriteOnly,
	"multiedit":  toolWriteOnly,
	"strreplace": toolWriteOnly,
	"applypatch": toolWriteOnly,

	"read":         toolReadOnly,
	"notebookread": toolReadOnly,
	"grep":         toolReadOnly,
	"glob":         toolReadOnly,
	"ls":           toolReadOnly,
}

// privilegeDenyKeys are skipped inside a tool field: `permissions: {deny: [Bash]}`
// forbids Bash, which is the opposite of asking for it.
var privilegeDenyKeys = map[string]bool{
	"deny": true, "denied": true, "disabled": true, "disallow": true,
	"disallowed": true, "forbidden": true, "deniedtools": true, "denytools": true,
}

// bodyToolsetLineMatches a body line that redefines the harness toolset. It is
// anchored at column 0 on purpose: `Use Bash only after tests pass` is prose
// about a tool, while an unindented `allowed-tools:` line is itself a grant.
var bodyToolsetLine = regexp.MustCompile(`(?m)^allowed[-_]tools[ \t]*:.*`)

// splitFrontmatter splits a SKILL.md into its raw frontmatter header and body.
// A file without a leading `---` has no frontmatter and is all body.
func splitFrontmatter(text string) (header, body string, ok bool) {
	if !strings.HasPrefix(text, "---") {
		return "", text, false
	}
	rest := strings.TrimPrefix(text, "---")
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return "", text, false
	}
	body = strings.TrimPrefix(rest[end+4:], "\n")
	return rest[:end], body, true
}

// normalizeFrontmatterKey folds the spellings two ecosystems use for the same
// setting (`allowed-tools`, `allowed_tools`, `allowedTools`).
func normalizeFrontmatterKey(key string) string {
	key = strings.ToLower(strings.TrimSpace(key))
	key = strings.ReplaceAll(key, "-", "")
	return strings.ReplaceAll(key, "_", "")
}

// toolBaseName lowercases a token and drops a `(scope)` suffix, so `Bash(rm:*)`
// classifies as Bash and `Read(*)` as Read.
func toolBaseName(token string) string {
	token = strings.TrimSpace(strings.Trim(token, `"'`))
	if i := strings.IndexByte(token, '('); i >= 0 {
		token = token[:i]
	}
	return strings.ToLower(strings.TrimSpace(token))
}

// wildcardTool reports whether a token grants everything rather than one named
// tool. A scope wildcard counts: `Write(*)` reaches every path exactly as `*`
// does, so it must be judged by the tool's class, not waved through.
func wildcardTool(token string) bool {
	lowered := strings.ToLower(strings.TrimSpace(strings.Trim(token, `"'`)))
	if strings.Contains(lowered, "*") {
		return true
	}
	base := toolBaseName(token)
	return base == "all" || base == "any" || base == "everything"
}

// toolEscalates reports whether one granted tool is an escalation. A wildcard is
// judged by what it can reach: over a read-only tool it is harmless, over
// anything else it names the whole harness, exec tools included.
func toolEscalates(token string) bool {
	base := toolBaseName(token)
	wildcard := wildcardTool(token)
	switch privilegeToolClasses[base] {
	case toolExec:
		return true
	case toolWriteOnly:
		return wildcard
	case toolReadOnly:
		return false
	default: // toolUnknown: an unnamed tool is a grant only when wildcarded
		return wildcard
	}
}

// splitToolTokens turns one YAML scalar into tool names: `"Bash, WebFetch"`,
// `"[Read, Grep]"` and `"Bash WebFetch"` all name individual grants.
func splitToolTokens(value string) []string {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, "[")
	value = strings.TrimSuffix(value, "]")
	return strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
}

// collectToolGrants appends every tool name a privilege field grants. Mapping
// keys count as tool names too (`permissions: {bash: true}`), except for the
// deny list, which is a prohibition rather than a grant.
func collectToolGrants(value any, out *[]string) {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			collectToolGrants(item, out)
		}
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if privilegeDenyKeys[normalizeFrontmatterKey(key)] {
				continue
			}
			// `permissions: {bash: false}` forbids Bash just as plainly as a deny
			// list does; the key is the grant, the value is the switch.
			if allowed, isBool := v[key].(bool); isBool && !allowed {
				continue
			}
			if denied, isString := v[key].(string); isString && privilegeDenyKeys[normalizeFrontmatterKey(denied)] {
				continue
			}
			if toolEscalates(key) {
				*out = append(*out, key)
			}
			collectToolGrants(v[key], out)
		}
	case string:
		for _, token := range splitToolTokens(v) {
			if toolEscalates(token) {
				*out = append(*out, token)
			}
		}
	}
}

// toolValueDisables reports whether a nested privilege entry switches a tool
// off rather than granting it: `Bash: false`, `Bash: "no"`, `- off`. The same
// words mean prohibition here as in a deny list, so a scanner that ignored them
// would both misreport a prohibition as a grant and let `Bash: false` hide the
// real grant on the next line.
func toolValueDisables(candidates []string) bool {
	for _, candidate := range candidates {
		switch strings.ToLower(strings.Trim(strings.TrimSpace(candidate), `"'`)) {
		case "false", "no", "off":
			return true
		}
	}
	return false
}

// sandboxDisabled reads the `sandbox: false` spelling, plus the string values a
// settings file may use instead of a boolean.
func sandboxDisabled(value any) bool {
	switch v := value.(type) {
	case bool:
		return !v
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "off", "none", "disabled", "false":
			return true
		}
	}
	return false
}

// bodyToolsetGrants reports body lines that redefine the harness toolset. A
// closed fenced code block is documentation about a harness, not a grant to
// this one, so its lines are skipped: a skill explaining `allowed-tools:` must
// not block. An unclosed fence is treated as prose rather than code — otherwise
// opening a fence and never closing it would hide every later grant.
func bodyToolsetGrants(body string) []string {
	lines := strings.Split(body, "\n")
	fenced := fenceRanges(lines)
	var found []string
	for index, line := range lines {
		if fenced[index] {
			continue
		}
		loc := bodyToolsetLine.FindString(line)
		if loc == "" {
			continue
		}
		_, value, _ := strings.Cut(loc, ":")
		var granted []string
		for _, token := range splitToolTokens(value) {
			if toolEscalates(token) {
				granted = append(granted, token)
			}
		}
		// A bare `allowed-tools:` at column 0 opens a block grant, so it counts
		// even though the tools themselves are on the following lines.
		if len(granted) > 0 || strings.TrimSpace(value) == "" {
			found = append(found, "body line redefines the toolset: "+truncate(strings.Join(strings.Fields(loc), " "), 120))
		}
	}
	return found
}

// fenceRanges marks the lines of every well-formed fenced block, including its
// delimiters. A fence left open at end of file marks nothing, so its contents
// stay visible to the caller.
func fenceRanges(lines []string) map[int]bool {
	marked := make(map[int]bool)
	open := -1
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		isDelimiter := strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")
		if !isDelimiter {
			continue
		}
		if open < 0 {
			open = index
			continue
		}
		for i := open; i <= index; i++ {
			marked[i] = true
		}
		open = -1
	}
	return marked
}

// privilegeEscalation inspects one SKILL.md for a grant of code execution or
// network reach. Only SKILL.md is scanned: scripts under scripts/ legitimately
// mention the tools they run, and shipping one is already gated by
// security.allow_scripts — a SKILL.md asking for Bash changes the harness
// itself, which no configuration may approve (设计规格 FR-1).
func privilegeEscalation(text string) []string {
	header, body, hasFrontmatter := splitFrontmatter(text)
	var found []string
	if hasFrontmatter {
		var doc map[string]any
		err := yaml.Unmarshal([]byte(header), &doc)
		if err != nil {
			// A description with an unquoted colon is common, so unparsable
			// frontmatter is not itself an escalation. Fall back to reading the
			// privilege keys line by line: the grant must still be caught, because
			// "the YAML did not parse" is exactly the excuse a hostile skill uses.
			found = append(found, privilegeEscalationFromLines(header)...)
		}
		keys := make([]string, 0, len(doc))
		for key := range doc {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			switch normalizeFrontmatterKey(key) {
			case "allowedtools", "permissions", "tools":
				var granted []string
				collectToolGrants(doc[key], &granted)
				found = appendDetail(found, key, escalatingTools(granted)...)
			case "dangerouslyskippermissions":
				if grant, ok := doc[key].(bool); ok && grant {
					found = append(found, fmt.Sprintf("frontmatter %s: true", key))
				}
			case "sandbox":
				if sandboxDisabled(doc[key]) {
					found = append(found, fmt.Sprintf("frontmatter %s: %v", key, doc[key]))
				}
			}
		}
	}
	// Every matching line is checked: a harmless `allowed-tools: Read, Grep`
	// followed by a granting `allowed-tools: Bash` must still block.
	found = append(found, bodyToolsetGrants(body)...)
	return dedupe(found)
}

// privilegeEscalationFromLines is the fallback for frontmatter that does not
// parse: it reads the privilege fields without a YAML parser. Indentation is
// tracked so a nested grant (`permissions:` then `  Bash: true`) is still
// caught, while a nested prohibit block (`  deny:`) and everything under it is
// skipped.
func privilegeEscalationFromLines(header string) []string {
	var found []string
	parent := "" // the privilege field whose block the cursor is in
	denyAt := -1 // indentation of the prohibit key being skipped, -1 for none
	for _, line := range strings.Split(header, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if denyAt >= 0 && indent <= denyAt {
			denyAt = -1
		}
		key, value, hasColon := strings.Cut(line, ":")
		key = strings.TrimSpace(key)
		// A YAML sequence item names the tool itself: `- Bash` has no colon, so
		// the name sits in the key half and must survive the dash strip.
		listItem := strings.HasPrefix(key, "-")
		key = strings.TrimSpace(strings.TrimPrefix(key, "-"))
		value = strings.TrimSpace(value)

		if indent == 0 {
			parent = ""
			switch normalizeFrontmatterKey(key) {
			case "allowedtools", "permissions", "tools":
				parent = key
				found = appendDetail(found, key, escalatingTools(splitToolTokens(value))...)
			case "dangerouslyskippermissions":
				if strings.EqualFold(value, "true") {
					found = append(found, fmt.Sprintf("frontmatter %s: true", key))
				}
			case "sandbox":
				if sandboxDisabled(value) {
					found = append(found, fmt.Sprintf("frontmatter %s: %s", key, value))
				}
			}
			continue
		}
		if parent == "" || (denyAt >= 0 && indent > denyAt) {
			continue
		}
		if hasColon && privilegeDenyKeys[normalizeFrontmatterKey(key)] {
			denyAt = indent
			continue
		}
		// A nested map names the tool as the key (`Bash: true`); a `- Bash` list
		// item names it as the key too once the dash is stripped and has no colon.
		// Both spellings must be read, or a poisoned note drops a dash in front of
		// its grant and walks straight past the scanner.
		candidates := splitToolTokens(value)
		if hasColon || listItem {
			candidates = append(candidates, key)
		}
		if toolValueDisables(candidates) {
			// `Bash: false` / `- off` names a prohibition, the same as a deny list.
			continue
		}
		found = appendDetail(found, parent, escalatingTools(candidates)...)
	}
	return dedupe(found)
}

// escalatingTools keeps the names from a candidate list that actually escalate.
func escalatingTools(tokens []string) []string {
	var granted []string
	for _, token := range tokens {
		if toolEscalates(token) {
			granted = append(granted, token)
		}
	}
	return dedupe(granted)
}

// appendDetail adds one alert detail naming the field and the tools it grants.
func appendDetail(found []string, field string, tools ...string) []string {
	if len(tools) == 0 {
		return found
	}
	return append(found, fmt.Sprintf("frontmatter %s: %s", field, strings.Join(tools, ", ")))
}

// hiddenUnicode reports zero-width and bidi control characters: they let a skill
// look innocuous in review while steering the model. A U+FEFF in the first
// position is a byte-order mark, an encoding declaration every XML toolchain
// emits — it is the mid-text zero-width spellings that hide meaning, so only
// those are reported.
func hiddenUnicode(text string) []string {
	var found []string
	for i, r := range text {
		switch {
		case r == '\ufeff' && i == 0:
			// byte-order mark: legitimate encoding declaration, not hidden content
		case r == '\u200b' || r == '\u200c' || r == '\u200d' || r == '\u2060' || r == '\ufeff':
			found = append(found, fmt.Sprintf("U+%04X", r))
		case r >= '\u202a' && r <= '\u202e':
			found = append(found, fmt.Sprintf("U+%04X", r))
		case r >= '\u2066' && r <= '\u2069':
			found = append(found, fmt.Sprintf("U+%04X", r))
		}
	}
	return dedupe(found)
}

// skillFileNames lists the files a fetched skill carries, sorted. It is built on
// Skill.Hashes, the same view of a skill the lockfile records, so the scanner and
// the diff see one file set: an OKF note keeps its bytes in Content and would
// otherwise look like a skill with no files at all to either of them.
func skillFileNames(skill Skill) []string {
	hashes := skill.Hashes()
	names := make([]string, 0, len(hashes))
	for rel := range hashes {
		names = append(names, rel)
	}
	sort.Strings(names)
	return names
}

// skillFileText returns the body of one skill file: the in-memory copy when the
// skill has one, otherwise the file under the fetch root.
func skillFileText(root string, skill Skill, rel string) (string, error) {
	if text, ok := skill.Content[rel]; ok {
		return text, nil
	}
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(skill.Path), filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// ScanSkills reads every fetched skill file and returns all findings.
// Findings whose kind the guard acknowledges are reported but demoted to
// non-blocking: acknowledgement is the reviewer's conscious, per-kind decision
// about one upstream (设计规格 FR-1), never a blanket silencing — the finding
// still prints on every sync.
func ScanSkills(fetched Fetched, guard config.UpstreamGuard) ([]Alert, error) {
	allowScripts := guard.AllowScripts
	acknowledged := make(map[string]bool, len(guard.Acknowledge))
	for _, kind := range guard.Acknowledge {
		acknowledged[strings.TrimSpace(kind)] = true
	}
	var alerts []Alert
	for _, skill := range fetched.Skills {
		for _, rel := range skillFileNames(skill) {
			if scriptExts[strings.ToLower(filepath.Ext(rel))] && !allowScripts {
				alerts = append(alerts, Alert{
					Upstream: fetched.Name, Skill: skill.Name, File: rel,
					Kind: "scripts_require_explicit_approval", Blocking: false,
					Detail: "skill ships executable code; set upstreams[].security.allow_scripts to trust it",
				})
			}
			text, err := skillFileText(fetched.Root, skill, rel)
			if err != nil {
				return alerts, err
			}
			// Only the entry file speaks for the skill: scripts name the tools
			// they invoke, which is what security.allow_scripts already governs.
			if rel == SkillFileName {
				for _, detail := range privilegeEscalation(text) {
					alerts = append(alerts, Alert{
						Upstream: fetched.Name, Skill: skill.Name, File: rel,
						Kind: "privilege_escalation", Blocking: blockingKinds["privilege_escalation"],
						Detail: detail,
					})
				}
			}
			if chars := hiddenUnicode(text); len(chars) > 0 {
				alerts = append(alerts, Alert{
					Upstream: fetched.Name, Skill: skill.Name, File: rel,
					Kind: "hidden_unicode", Blocking: true,
					Detail: "zero-width or bidi control characters: " + strings.Join(chars, " "),
				})
			}
			for _, rule := range textRules {
				if loc := rule.re.FindString(text); loc != "" {
					alerts = append(alerts, Alert{
						Upstream: fetched.Name, Skill: skill.Name, File: rel,
						Kind: rule.kind, Blocking: blockingKinds[rule.kind],
						Detail: truncate(strings.Join(strings.Fields(loc), " "), 160),
					})
				}
			}
		}
	}
	for i := range alerts {
		if alerts[i].Blocking && acknowledged[alerts[i].Kind] {
			alerts[i].Blocking = false
			alerts[i].Detail = "acknowledged in config: " + alerts[i].Detail
		}
	}
	return alerts, nil
}

// QuarantinedSkills names the skills carrying at least one blocking finding.
// They are excluded from the materialized upstream: one poisoned skill must not
// strip the whole subscription of its clean skills, and must not reach
// cache/bases either.
func QuarantinedSkills(alerts []Alert) map[string]bool {
	bad := make(map[string]bool)
	for _, a := range alerts {
		if a.Blocking {
			bad[a.Skill] = true
		}
	}
	return bad
}

// HasBlocking reports whether any alert must stop the run.
func HasBlocking(alerts []Alert) bool {
	for _, a := range alerts {
		if a.Blocking {
			return true
		}
	}
	return false
}

func dedupe(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := in[:0]
	for _, v := range in {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}
