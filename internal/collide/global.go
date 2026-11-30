package collide

// E3 跨项目普世化 (设计规格 §11): a lesson that recurs across independent projects
// may be promoted into the user-level global rules file. This file holds the
// three machine-checkable halves of that promotion: collecting what other
// projects already carry (so Stage 2 can see a recurrence), the purity gate (a
// global rule leaks into every session, so it must be a pure behavioural
// lesson), and the global target resolution.

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/config"
)

// RuleTargetGlobal is the RuleTarget state a scope=global proposal carries. It
// is its own state rather than a reuse of claude_md because the default global
// file happens to be ~/.claude/CLAUDE.md today but is configurable, and apply
// must never confuse "the user-level file" with "a repository's CLAUDE.md".
const RuleTargetGlobal = "global_rules_file"

// Valid rule scopes. Empty and "project" both mean the project layer: the field
// is omitempty so older reports and fresh-addition proposals never name it.
const (
	RuleScopeProject = "project"
	RuleScopeGlobal  = "global"
)

// crossProjectExcerptRunes caps one project's contribution to the cross-project
// summary. The summary exists so the model can recognise "this lesson already
// exists elsewhere", which the first lines of a marker block answer; a longer
// excerpt would spend prompt budget restating rules the current cluster never
// collides with.
const crossProjectExcerptRunes = 500

// crossProjectTotalRunes caps the whole cross-project summary. Every cluster in
// the bucket shares this one input, so without a ceiling a user with many
// configured projects would pay for the union of all their rule files on every
// Stage 2 call.
const crossProjectTotalRunes = 4000

// crossProjectRule is one project's marker-block summary in the Stage 2 input.
// The label is a scope id when the project is configured and the directory base
// name otherwise — never an absolute path, because grouping is all the model
// needs and the path is local routing information.
type crossProjectRule struct {
	Project string `json:"project"`
	Excerpt string `json:"excerpt"`
}

// MarkerBlockRules extracts the lines inside the Memory Collider-owned marker block.
// Cross-project and global summaries deliberately carry only the owned block:
// the rest of a rules file is the user's hand-written prose, which the model
// does not need for recurrence detection and which privacy minimisation says
// should not leave the machine without a reason.
func MarkerBlockRules(content string) string {
	var lines []string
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
		if inside && strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

// MarkerBlockExcerpt is the marker-wrapped form of the owned block. It exists
// because the global excerpt has two jobs the plain summary cannot do at once:
// stay free of the user's hand-written prose (privacy minimisation), yet keep
// the marker lines, because supersede verification is line-based inside the
// markers — an excerpt without them matches nothing, and a model quoting a
// rule it plainly saw would be rejected.
func MarkerBlockExcerpt(content string) string {
	rules := MarkerBlockRules(content)
	if strings.TrimSpace(rules) == "" {
		return ""
	}
	return RulesSectionStart + "\n" + rules + "\n" + RulesSectionEnd
}

// RulesFileOfRoot reads whichever of AGENTS.md/CLAUDE.md exists under root, in
// the same preference order resolveRuleTarget uses, so the summary cannot
// describe a file proposals would never land in. Exported because the E4a
// project-rules audit (设计规格 §13) discovers a project's rules file by exactly
// the resolution apply would use — auditing a file proposals never land in
// would measure rules nobody executes.
func RulesFileOfRoot(root string) (string, bool) {
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		path := filepath.Join(root, name)
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		return string(raw), true
	}
	return "", false
}

// crossProjectRules summarises the marker-block rules of every known project
// for the Stage 2 payload. Projects with no owned rules contribute nothing:
// an empty entry would only tell the model a project exists, which is not
// evidence about recurrence. Roots are de-duplicated because the configured
// registry and the applied-rule history overlap heavily in practice.
func crossProjectRules(projects []ProjectRoot, mask func(string) string) []crossProjectRule {
	seen := map[string]bool{}
	var out []crossProjectRule
	total := 0
	for _, project := range projects {
		root := filepath.Clean(config.ExpandPath(project.Root))
		if root == "." || root == string(filepath.Separator) || seen[root] {
			continue
		}
		seen[root] = true
		content, ok := RulesFileOfRoot(root)
		if !ok {
			continue
		}
		rules := MarkerBlockRules(content)
		if strings.TrimSpace(rules) == "" {
			continue
		}
		excerpt := truncateRunes(rules, crossProjectExcerptRunes)
		if mask != nil {
			excerpt = mask(excerpt)
		}
		if total+len(excerpt) > crossProjectTotalRunes {
			// The cap is a truncation, not a failure: the projects that fit are
			// still cross-project evidence, and the dropped ones simply cannot
			// support a promotion this run.
			break
		}
		total += len(excerpt)
		label := project.Scope
		if label == "" {
			label = filepath.Base(root)
		}
		out = append(out, crossProjectRule{Project: label, Excerpt: excerpt})
	}
	return out
}

// globalRuleTarget resolves the user-level rules file the way resolveRuleTarget
// resolves a project file, except there is nothing to pick: the path is the
// configured one, and a missing file is a create, never an unresolved target.
func globalRuleTarget(path string) resolvedRuleTarget {
	if strings.TrimSpace(path) == "" {
		return resolvedRuleTarget{State: RuleTargetUnresolved}
	}
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		return resolvedRuleTarget{Path: path, State: RuleTargetGlobal, Exists: true, Content: string(raw), Scope: "global"}
	case os.IsNotExist(err):
		return resolvedRuleTarget{Path: path, State: RuleTargetGlobal, Scope: "global"}
	default:
		// As with project targets, a permission error is not absence.
		return resolvedRuleTarget{Path: path, State: RuleTargetGlobal, Scope: "global", Err: err}
	}
}

// Secret and path shapes a pure behavioural lesson never carries. The list is
// deliberately short and conservative: the gate exists to catch a proposal that
// smuggles project context into every session, not to be a general secret
// scanner — L1 redaction already handles real secrets in the payload, and a
// false positive here costs a human review round-trip.
var globalImpurityPatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"absolute_path", regexp.MustCompile(`(/Users/|/home/|~/|[A-Za-z]:\\Users\\)`)},
	{"aws_key", regexp.MustCompile(`AKIA[0-9A-Z]{16}`)},
	{"token_prefix", regexp.MustCompile(`(sk-[A-Za-z0-9_-]{10,}|ghp_[A-Za-z0-9]{10,}|github_pat_[A-Za-z0-9_]{10,}|xox[baprs]-[A-Za-z0-9-]{10,})`)},
	{"bearer_token", regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._-]{10,}`)},
	{"long_hex", regexp.MustCompile(`\b[0-9a-f]{32,}\b`)},
	{"long_base64", regexp.MustCompile(`\b[A-Za-z0-9+/]{40,}={0,2}\b`)},
}

// projectNameTokens tokenises the rule the way a reader would: on any run of
// non-alphanumeric characters. A project name is only matched as a whole token
// so a short id like "omp" does not fire inside "compensate".
func projectNameTokens(rule string) map[string]bool {
	out := map[string]bool{}
	for _, token := range strings.FieldsFunc(strings.ToLower(rule), func(r rune) bool {
		return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '-' && r != '_'
	}) {
		if token != "" {
			out[token] = true
		}
	}
	return out
}

// GlobalPurityProblem enforces the privacy semantics of 设计规格 §11: a global
// rule is repeated into every session of every project, so it must be a pure
// behavioural lesson — no paths, no project names, no secret shapes. Projects
// are the configured registry plus any historical roots, because a rule that
// names the project it was learned in is exactly the leak this gate exists for.
func GlobalPurityProblem(rule string, projects []ProjectRoot) string {
	for _, pattern := range globalImpurityPatterns {
		if pattern.re.MatchString(rule) {
			return "global_rule_impure:" + pattern.name
		}
	}
	tokens := projectNameTokens(rule)
	for _, project := range projects {
		names := []string{filepath.Base(filepath.Clean(config.ExpandPath(project.Root)))}
		if id, ok := strings.CutPrefix(project.Scope, "project:"); ok {
			names = append(names, id)
		}
		for _, name := range names {
			name = strings.ToLower(strings.TrimSpace(name))
			// A name shorter than three characters is too generic to ban as a
			// token: refusing "go" or "py" would make ordinary behavioural rules
			// unwritable, and a two-letter leak is not how project context travels.
			if len(name) >= 3 && tokens[name] {
				return "global_rule_impure:project_name:" + name
			}
		}
	}
	return ""
}
