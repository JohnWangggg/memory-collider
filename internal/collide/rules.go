package collide

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/config"
)

// The rules-file block is delimited rather than appended as a bare bullet: the
// reviewer must be able to see which lines collider owns, and rollback must be able to
// reason about an exact span instead of guessing which bullet in a hand-edited
// rules file came from this tool.
const (
	RulesSectionStart = "<!-- memory-collider-rules:start -->"
	RulesSectionEnd   = "<!-- memory-collider-rules:end -->"
)

// Rule target states recorded in the report. They are strings rather than booleans
// because "create AGENTS.md" and "nobody resolved a target" are both empty-file
// states but must not be treated the same at apply time.
const (
	RuleTargetAgents        = "agents_md"
	RuleTargetClaude        = "claude_md"
	RuleTargetCreateAgents  = "create_agents_md"
	RuleTargetUnresolved    = "unresolved"
	maxNewRuleRunes         = 280
	rulesContextPromptRunes = 4000
)

// resolvedRuleTarget is the local answer to "where may this lesson land". The
// model never sees the absolute path: it only receives the existing file's prose
// as context. The path is resolved again from the report at apply time, so a
// model cannot turn a proposal into a write outside the reviewed destination.
type resolvedRuleTarget struct {
	Path    string
	State   string
	Exists  bool
	Content string
	Scope   string
	Err     error
}

// resolveRuleTarget picks the rules file for a project hint. A configured
// project root wins over the raw hint because Claude Code often records a
// subdirectory as the session cwd; without the registry the rule would land in a
// package directory nobody reads. With no configured match the hint itself is
// the root, which is the documented simple fallback.
func resolveRuleTarget(projectHint string, projects []ProjectRoot) resolvedRuleTarget {
	hint := strings.TrimSpace(projectHint)
	if hint == "" {
		return resolvedRuleTarget{State: RuleTargetUnresolved}
	}
	hint = config.ExpandPath(hint)
	if !filepath.IsAbs(hint) {
		// A project title or a Mem thread label is not a filesystem destination.
		// Treating it as relative to collider's own cwd would make the target depend on
		// where the command happened to be started.
		return resolvedRuleTarget{State: RuleTargetUnresolved}
	}
	hint = filepath.Clean(hint)

	root, scope := hint, ""
	best := 0
	for _, project := range projects {
		candidate := filepath.Clean(config.ExpandPath(project.Root))
		if candidate == "." || candidate == string(filepath.Separator) {
			continue
		}
		if pathWithin(hint, candidate) && len(candidate) > best {
			root, scope, best = candidate, project.Scope, len(candidate)
		}
	}

	for _, candidate := range []struct {
		name  string
		state string
	}{
		{"AGENTS.md", RuleTargetAgents},
		{"CLAUDE.md", RuleTargetClaude},
	} {
		path := filepath.Join(root, candidate.name)
		info, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			// A permission or IO error is not absence: treating it as absence would
			// turn apply into a create beside a file the operator simply cannot read.
			return resolvedRuleTarget{Path: path, State: candidate.state, Scope: scope, Err: err}
		}
		if info.IsDir() {
			continue
		}
		raw, readErr := os.ReadFile(path)
		return resolvedRuleTarget{
			Path: path, State: candidate.state, Exists: true, Content: string(raw), Scope: scope, Err: readErr,
		}
	}
	return resolvedRuleTarget{
		Path: filepath.Join(root, "AGENTS.md"), State: RuleTargetCreateAgents, Scope: scope,
	}
}

// pathWithin answers whether path is root or inside it. filepath.Rel is used
// rather than strings.HasPrefix so /repo-old does not count as inside /repo.
func pathWithin(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// ValidateRuleText enforces the part of the new-rule contract a machine can
// check: one bullet, one line, and short enough that a rules file does not grow
// a paragraph masquerading as a rule. Whether the imperative is vague is a human
// judgement; whether it is a bullet is not.
func ValidateRuleText(rule string) string {
	trimmed := strings.TrimSpace(rule)
	if trimmed == "" {
		return "empty"
	}
	if strings.Contains(trimmed, "\n") || strings.Contains(trimmed, "\r") {
		return "not_a_single_line"
	}
	if !strings.HasPrefix(trimmed, "- ") {
		return "not_a_bullet"
	}
	if runeLen(trimmed) > maxNewRuleRunes {
		return "too_long"
	}
	return ""
}

// ruleBody normalizes the bullet away for duplicate comparison. The comparison
// deliberately ignores capitalization, whitespace and final punctuation: "Read
// the build log." and "- read  the build log" are the same rule to a human.
func ruleBody(rule string) string {
	body := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rule), "- "))
	body = strings.Join(strings.Fields(strings.ToLower(body)), " ")
	return strings.TrimRight(body, " .。．;；")
}

// DuplicateRule answers whether the target already carries the rule. It is a
// deliberately simple substring check over normalized prose, per the design: a
// semantic duplicate detector would need a model, and this gate exists precisely
// because the model's judgement is not trusted unsupervised.
func DuplicateRule(content, rule string) bool {
	needle := ruleBody(rule)
	if needle == "" {
		return false
	}
	haystack := strings.Join(strings.Fields(strings.ToLower(content)), " ")
	return strings.Contains(haystack, needle)
}

// AppendRule returns the rules-file content with the bullet inside the
// Memory Collider-owned marker block, creating the block (and a minimal document) as
// needed. It is pure: apply decides where the bytes go and the transaction owns
// the write.
//
// The placement is also the answer to the magpie coexistence question of
// 设计规格 §11: a fresh block is always appended after all existing content.
// The correctness argument is deliberately simple — magpie owns exactly the
// span between its own begin/end markers, wherever that span sits, so bytes
// appended after the final byte of the file can never land inside it. There is
// no second case to reason about: once a Memory Collider block exists the edit goes
// inside collider's own markers, which magpie does not manage either.
func AppendRule(existing, rule string) string {
	rule = strings.TrimSpace(rule)
	if strings.TrimSpace(existing) == "" {
		return "# Rules\n\n## Memory Collider Rules\n\n" + RulesSectionStart + "\n" + rule + "\n" + RulesSectionEnd + "\n"
	}

	start := strings.Index(existing, RulesSectionStart)
	if start >= 0 {
		endOffset := strings.Index(existing[start:], RulesSectionEnd)
		if endOffset >= 0 {
			end := start + endOffset
			prefix := strings.TrimRight(existing[:end], "\n") + "\n"
			return prefix + rule + "\n" + existing[end:]
		}
	}

	base := strings.TrimRight(existing, "\n") + "\n"
	return base + "\n## Memory Collider Rules\n\n" + RulesSectionStart + "\n" + rule + "\n" + RulesSectionEnd + "\n"
}

// supersededRuleMatches finds marker-block bullet lines whose text starts with
// the model-quoted prefix. The match is deliberately line-based rather than a
// substring search: a supersede is an edit to one owned rule, not permission to
// rewrite prose elsewhere in the user's rules file.
func supersededRuleMatches(content, prefix string) []string {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		return nil
	}
	var matches []string
	inside := false
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		switch strings.TrimSpace(line) {
		case RulesSectionStart:
			inside = true
			continue
		case RulesSectionEnd:
			inside = false
			continue
		}
		if inside {
			trimmed := strings.TrimSpace(line)
			if !strings.HasPrefix(trimmed, "- ") {
				continue
			}
			// Accept either the literal bullet prefix ("- foo...") or the verbatim
			// start of the bullet body ("foo...") when the model omits "- ", while
			// still requiring an exact start-of-rule match inside the marker block.
			if strings.HasPrefix(trimmed, prefix) || (!strings.HasPrefix(prefix, "- ") && strings.HasPrefix(strings.TrimPrefix(trimmed, "- "), prefix)) {
				matches = append(matches, line)
			}
		}
	}
	return matches
}

// supersededRuleInExcerpt answers the rule the model could actually have seen
// in the exact visible excerpt. Rules outside that excerpt are invisible to
// Stage 2 even though they are present on disk, so they cannot validate a
// supersede claim.
func supersededRuleInExcerpt(excerpt, prefix string) (line string, count int) {
	matches := supersededRuleMatches(excerpt, prefix)
	if len(matches) == 1 {
		line = matches[0]
	}
	return line, len(matches)
}

// ReplaceRule substitutes one Memory Collider-owned bullet inside the marker block.
// It is line-for-line replacement, so success cannot leave an empty-line residue
// behind. A missing or ambiguous prefix changes nothing and reports false.
func ReplaceRule(existing, supersedes, newRule string) (string, bool) {
	matches := supersededRuleMatches(existing, supersedes)
	if len(matches) != 1 {
		return existing, false
	}
	target := matches[0]
	newRule = strings.TrimSpace(newRule)

	var b strings.Builder
	b.Grow(len(existing) + len(newRule) - len(target))
	inside := false
	replaced := false
	for _, raw := range strings.SplitAfter(existing, "\n") {
		if raw == "" {
			continue
		}
		line := raw
		ending := ""
		if strings.HasSuffix(line, "\n") {
			line = strings.TrimSuffix(line, "\n")
			ending = "\n"
		}
		if strings.HasSuffix(line, "\r") {
			line = strings.TrimSuffix(line, "\r")
			if ending == "\n" {
				ending = "\r\n"
			} else {
				ending = "\r"
			}
		}

		switch strings.TrimSpace(line) {
		case RulesSectionStart:
			inside = true
		case RulesSectionEnd:
			inside = false
		}
		if inside && !replaced && line == target {
			b.WriteString(newRule + ending)
			replaced = true
			continue
		}
		b.WriteString(raw)
	}
	if !replaced {
		return existing, false
	}
	return b.String(), true
}

// rulesPromptContext is what Stage 2 may know about a cluster's destination:
// the prose style of the existing rules file, never its absolute path. The path
// is local routing information; the prose is what the model needs to write in
// the user's own language.
type rulesPromptContext struct {
	ClusterID string `json:"cluster_id"`
	State     string `json:"state"`
	Exists    bool   `json:"exists"`
	Excerpt   string `json:"excerpt,omitempty"`
}

// rulesFilePromptExcerpt guarantees that the owned marker block survives the
// prompt truncation. Real AGENTS.md files often carry several thousand runes of
// hand-written operating manual before Memory Collider's small block at the end; a
// plain prefix truncation hid exactly the rules a supersede proposal must quote.
// The owned block comes first because it is the verification surface, followed
// by as much surrounding prose as fits for language and style.
func rulesFilePromptExcerpt(content string, maxRunes int) string {
	marker := MarkerBlockExcerpt(content)
	if strings.TrimSpace(marker) == "" {
		return truncateRunes(content, maxRunes)
	}
	if runeLen(marker) >= maxRunes {
		return truncateRunes(marker, maxRunes)
	}
	remaining := maxRunes - runeLen(marker) - 2
	outside := rulesFileOutsideMarker(content)
	if strings.TrimSpace(outside) == "" || remaining <= 0 {
		return marker
	}
	return marker + "\n\n" + truncateRunes(outside, remaining)
}

// rulesFileOutsideMarker removes the whole owned block, markers included. The
// prompt may use the rest as style evidence, but only the removed block may ever
// validate a supersede.
func rulesFileOutsideMarker(content string) string {
	var lines []string
	inside := false
	for _, raw := range strings.Split(content, "\n") {
		switch strings.TrimSpace(strings.TrimSuffix(raw, "\r")) {
		case RulesSectionStart:
			inside = true
			continue
		case RulesSectionEnd:
			inside = false
			continue
		}
		if !inside {
			lines = append(lines, raw)
		}
	}
	return strings.Join(lines, "\n")
}

// rulesExcerptMap indexes the exact prompt excerpts by cluster for Stage 2.5.
// Only non-empty excerpts are stored: an absent file and an empty file both have
// no rule text that can validate a supersede.
func rulesExcerptMap(rows []rulesPromptContext) map[string]string {
	if len(rows) == 0 {
		return nil
	}
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		if row.ClusterID != "" && row.Excerpt != "" {
			out[row.ClusterID] = row.Excerpt
		}
	}
	return out
}

// rulesContextFor builds one context row per cluster. Rows are keyed by cluster
// id rather than by path so the payload carries no absolute paths beyond the
// project_hint already present in the cluster itself.
func rulesContextFor(clusters []Cluster, projects []ProjectRoot, mask func(string) string) []rulesPromptContext {
	out := make([]rulesPromptContext, 0, len(clusters))
	for _, cluster := range clusters {
		target := resolveRuleTarget(trustedProjectHint(cluster), projects)
		row := rulesPromptContext{ClusterID: cluster.ClusterID, State: target.State, Exists: target.Exists}
		if target.Exists && target.Err == nil {
			excerpt := rulesFilePromptExcerpt(target.Content, rulesContextPromptRunes)
			if mask != nil {
				excerpt = mask(excerpt)
			}
			row.Excerpt = excerpt
		}
		out = append(out, row)
	}
	return out
}
