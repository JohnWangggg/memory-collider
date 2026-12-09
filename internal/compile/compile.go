// Package compile turns one canonical skill into the four write destinations
// declared in config. It plans every file first and writes nothing, so a caller
// can show the diff, back up the old bytes, and only then commit.
package compile

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

// Actions a plan can carry.
const (
	ActionCreate = "create"
	ActionUpdate = "update"
	ActionSkip   = "skip"
	ActionRefuse = "refuse"
)

// namePattern is the Agent Skills specification's constraint on a skill name,
// quoted: "Max 64 characters. Lowercase letters, numbers, and hyphens only. Must
// not start or end with a hyphen." (agentskills.io/specification)
//
// The previous pattern required single hyphens between alphanumeric runs, which
// also forbade `my--skill` — a name the ecosystem publishes and every conforming
// client loads. Snapshotting such a skill worked; compiling it was refused with
// "must be kebab-case", so the tool rejected a name the standard accepts.
var namePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// File is one file the compiler intends to touch, with the bytes it would write.
type File struct {
	Target   string `json:"target"`
	Scope    string `json:"scope"` // global | project:<id>
	Path     string `json:"path"`
	Action   string `json:"action"`
	Detail   string `json:"detail,omitempty"`
	Content  []byte `json:"-"`
	Previous []byte `json:"-"`
	// Mode is the permission the file must have once written. A skill that ships
	// scripts/check.sh arrives executable or it does not work at all.
	Mode os.FileMode `json:"-"`
	// DetachPath names a symlink the writer must remove before writing. A
	// `copy_detach` policy turns an external symlink into a real copy this binary
	// owns; without the removal, writing `<dir>/SKILL.md` lands inside whatever
	// tree the link points at.
	DetachPath string `json:"-"`
}

// Plan builds every file a single skill needs for one resolved target. A skip or
// refuse plan carries no content, so callers can report it without guessing.
//
// The target arrives resolved because a project target path is relative to its
// repository: passing a bare config.Target let "./AGENTS.md" resolve against
// whatever directory collider was started from, so a project rule could land in the
// wrong repository or in none.
func Plan(sk skill.Skill, target config.ResolvedTarget) ([]File, error) {
	return PlanWithin(sk, target, os.ReadFile)
}

// Reader returns the current bytes at path. Planning through a caller-supplied
// reader is what lets a run that writes several skills into one shared file see
// its own earlier writes: an AGENTS.md planned against the disk alone would drop
// every block but the last one.
type Reader func(path string) ([]byte, error)

// PlanWithin is Plan against a caller's view of the filesystem.
func PlanWithin(sk skill.Skill, target config.ResolvedTarget, read Reader) ([]File, error) {
	if read == nil {
		read = os.ReadFile
	}
	resolved := target.Resolved()
	plans, err := planFor(sk, resolved, read)
	if err != nil {
		return nil, err
	}
	for index := range plans {
		plans[index].Scope = target.Scope
		// Compiled targets are project files meant to be read and committed, not
		// secrets: 0644/0755 like any other checked-in config. Only the canonical
		// copy and state under ~/.memory-collider stay 0600.
		if plans[index].Mode == 0 && plans[index].Action != ActionSkip {
			plans[index].Mode = 0o644
		}
	}
	return plans, nil
}

// planFor dispatches on the target type. Every planner reads through read, never
// through the disk directly, so a caller's overlay is honoured end to end.
func planFor(sk skill.Skill, target config.Target, read Reader) ([]File, error) {
	switch target.Type {
	case "claude_code", "agents_standard":
		return planSkillDir(sk, target, read)
	case "agents_md":
		return planFencedBlock(sk, target, read)
	case "cursor":
		return planCursorRule(sk, target, read)
	case "nowledge_mem_mcp":
		return nil, nil // pushed over MCP, never written to disk
	default:
		return nil, fmt.Errorf("unknown target type %q", target.Type)
	}
}

// PlanAll is Plan across every target for a skill set.
func PlanAll(skills []skill.Skill, targets []config.ResolvedTarget) ([]File, error) {
	var plans []File
	for _, sk := range skills {
		for _, target := range targets {
			next, err := Plan(sk, target)
			if err != nil {
				return plans, fmt.Errorf("%s: %w", sk.Name, err)
			}
			plans = append(plans, next...)
		}
	}
	return plans, nil
}

// ValidateFrontmatter enforces what a harness will accept, quoting the Agent Skills
// specification: a name of lowercase letters, digits and hyphens with no leading or
// trailing hyphen and at most 64 characters, a description present and at most 1024
// characters, and a compatibility note of at most 500 characters.
func ValidateFrontmatter(sk skill.Skill) error {
	if !namePattern.MatchString(sk.Name) || len(sk.Name) > 64 {
		return fmt.Errorf("name %q must be lowercase letters, digits and hyphens with no leading or trailing hyphen, at most 64 chars", sk.Name)
	}
	desc := strings.TrimSpace(sk.Description)
	if desc == "" {
		return fmt.Errorf("skill %s has no description; harnesses ignore it", sk.Name)
	}
	if len([]rune(desc)) > 1024 {
		return fmt.Errorf("description of %s is %d chars, over the 1024 limit", sk.Name, len([]rune(desc)))
	}
	// The specification caps compatibility at 500 characters. Enforcing it here is
	// what keeps this binary from compiling a skill that other clients silently
	// drop — the author would never learn why their skill stopped loading.
	if len([]rune(sk.Compatibility)) > 500 {
		return fmt.Errorf("compatibility of %s is %d chars, over the 500 limit (agentskills.io/specification)", sk.Name, len([]rune(sk.Compatibility)))
	}
	return nil
}

func planSkillDir(sk skill.Skill, target config.Target, read Reader) ([]File, error) {
	if err := ValidateFrontmatter(sk); err != nil {
		return nil, err
	}
	root := target.Path // already resolved against its scope root by Plan
	dir := filepath.Join(root, sk.Name)
	detach := false
	if info, err := os.Lstat(dir); err == nil && info.Mode()&os.ModeSymlink != 0 {
		resolved, followErr := symlinkDecision(dir, policyOf(target))
		switch {
		case followErr != nil:
			// Either the link is dangling or it points outside our own tree. Both are
			// cases where writing "through" it would put our bytes somewhere we do not
			// manage, so the safest answer is the same warning as before.
			return []File{{
				Target: target.Type, Path: dir, Action: ActionSkip,
				Detail: fmt.Sprintf("external symlink (%s); run `collider adopt %s` to take ownership", policyOf(target), dir),
			}}, nil
		case resolved != "":
			// follow_canonical: the link already points at our own canonical copy, so
			// the target and the source are one file and writing again would be a
			// no-op that also churns the mtime.
			return []File{{
				Target: target.Type, Path: dir, Action: ActionSkip,
				Detail: fmt.Sprintf("symlink into canonical (%s); the canonical copy is the source", resolved),
			}}, nil
		default:
			// copy_detach: replace the link with a real copy this binary owns.
			detach = true
		}
	}

	for _, rel := range sortedAssetKeys(sk) {
		// A companion path is joined onto the target directory: an absolute or
		// parent-relative key would write outside the skill's own directory
		// (the value comes from a fetched upstream, not from this binary).
		if !safeAssetPath(rel) {
			return []File{{
				Target: target.Type, Path: dir, Action: ActionRefuse,
				Detail: fmt.Sprintf("companion file %q escapes the skill directory", rel),
			}}, nil
		}
	}

	plans := []File{filePlan(read, target, filepath.Join(dir, "SKILL.md"), []byte(sk.Target()), 0o644)}
	if detach {
		plans[0].DetachPath = dir
		plans[0].Detail = "replacing an external symlink with a copy (symlink_policy: copy_detach)"
	}
	// Companion files travel with the skill: a SKILL.md that points at
	// references/checklist.md is broken at the target if only the body landed.
	// Each one keeps the mode it has in canonical/, so a shipped script stays
	// executable at every destination.
	for _, rel := range sortedAssetKeys(sk) {
		asset := sk.Assets[rel]
		companion := filepath.Join(dir, filepath.FromSlash(rel))
		if assetMode(asset, rel)&0o111 != 0 && !sk.AllowScripts {
			// A fetched skill's script arrives executable unless someone approved
			// it. Writing it anyway would make `collider sync`'s scripts_require_explicit
			// _approval alert the only thing standing between a stranger's shell
			// script and a +x file in the user's skill directory.
			plans = append(plans, File{
				Target: target.Type, Path: companion, Action: ActionRefuse,
				Detail: fmt.Sprintf("scripts_require_explicit_approval: %s ships executable code; set upstreams[].security.allow_scripts to trust it", rel),
			})
			continue
		}
		plans = append(plans, filePlan(read, target, companion, []byte(asset.Body), assetMode(asset, rel)))
	}
	return plans, nil
}

func sortedAssetKeys(sk skill.Skill) []string {
	keys := make([]string, 0, len(sk.Assets))
	for key := range sk.Assets {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func planFencedBlock(sk skill.Skill, target config.Target, read Reader) ([]File, error) {
	path := target.Path // already resolved against its scope root by Plan
	if sk.DisableModelInvocation {
		return []File{{
			Target: target.Type, Path: path, Action: ActionRefuse,
			Detail: "manual-invocation skill (disable-model-invocation: true) cannot be inlined into always-on target " + target.Type + "; compile to a skill-dir target instead",
		}}, nil
	}
	existing, err := read(path)
	exists := err == nil
	if err != nil && !os.IsNotExist(err) {
		// Unreadable is not absent: injecting a block into an AGENTS.md we could
		// not read would replace the whole file with one fenced section.
		return []File{{
			Target: target.Type, Path: path, Action: ActionRefuse,
			Detail: fmt.Sprintf("cannot read %s: %v", path, err),
		}}, nil
	}
	before := ""
	if exists {
		before = string(existing)
	}
	block := fenceBody(sk, target)
	next, err := injectFenced(before, sk.Name, block)
	if err != nil {
		return nil, err
	}
	if exists && next == before {
		return []File{{Target: target.Type, Path: path, Action: ActionSkip, Detail: "fenced block already up to date"}}, nil
	}
	return []File{filePlan(read, target, path, []byte(next), 0o644)}, nil
}

// injectFenced replaces only the block it owns: text outside the fence is copied
// through byte for byte, so a hand-written AGENTS.md never loses a line.
func injectFenced(content, name, block string) (string, error) {
	begin := `<!-- memory-collider:begin id="` + name + `"`
	end := "<!-- memory-collider:end -->"
	start := strings.Index(content, begin)
	if start < 0 {
		if strings.TrimSpace(content) == "" {
			return block + "\n", nil
		}
		separator := "\n"
		if !strings.HasSuffix(content, "\n") {
			separator = "\n\n"
		}
		return content + separator + block + "\n", nil
	}
	rest := content[start:]
	closing := strings.Index(rest, end)
	if closing < 0 {
		return "", fmt.Errorf("fenced block for %s has no closing marker; fix it by hand rather than guessing", name)
	}
	tail := rest[closing+len(end):]
	return content[:start] + block + tail, nil
}

func fenceBody(sk skill.Skill, target config.Target) string {
	body := strings.TrimSpace(sk.Body)
	if body == "" {
		body = strings.TrimSpace(sk.Target())
	}
	mode := target.Mode
	if mode == "" || mode == "guardrails_summary" {
		budget := target.MaxTokens
		if budget <= 0 {
			budget = 300
		}
		body = truncateTokens(body, budget)
	}
	hash := hashOf(body)
	return fmt.Sprintf("<!-- memory-collider:begin id=%q hash=%q -->\n### %s\n\n%s\n<!-- memory-collider:end -->",
		sk.Name, hash, sk.Name, body)
}

func planCursorRule(sk skill.Skill, target config.Target, read Reader) ([]File, error) {
	if err := ValidateFrontmatter(sk); err != nil {
		return nil, err
	}
	root := target.Path // already resolved against its scope root by Plan
	path := filepath.Join(root, sk.Name+".mdc")
	if sk.DisableModelInvocation {
		return []File{{
			Target: target.Type, Path: path, Action: ActionRefuse,
			Detail: "manual-invocation skill (disable-model-invocation: true) cannot be inlined into always-on target " + target.Type + "; compile to a skill-dir target instead",
		}}, nil
	}
	existing, readErr := read(path)
	if readErr != nil && !os.IsNotExist(readErr) {
		return []File{{
			Target: target.Type, Path: path, Action: ActionRefuse,
			Detail: fmt.Sprintf("cannot read %s: %v", path, readErr),
		}}, nil
	}
	if readErr == nil {
		if !strings.Contains(string(existing), "managed_by: memory-collider") {
			return []File{{
				Target: target.Type, Path: path, Action: ActionSkip,
				Detail: "file is not marked `managed_by: memory-collider`; leaving it alone",
			}}, nil
		}
	}
	rule := fmt.Sprintf("---\ndescription: %s\nglobs: [\"**/*\"]\nalwaysApply: false\nmanaged_by: memory-collider\n---\n\n%s\n",
		strconv.Quote(sk.Description), strings.TrimSpace(sk.Body))
	return []File{filePlan(read, target, path, []byte(rule), 0o644)}, nil
}

// safeAssetPath reports whether a companion key stays inside the skill directory.
func safeAssetPath(rel string) bool {
	if rel == "" || filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") {
		return false
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel)))
	return clean != ".." && !strings.HasPrefix(clean, "../") && !strings.HasPrefix(clean, "./")
}

// assetMode is the permission the canonical copy carries; an asset loaded without
// a mode (a caller that rebuilt the set by hand) falls back to the extension.
func assetMode(asset skill.Asset, rel string) os.FileMode {
	if asset.Mode != 0 {
		return asset.Mode
	}
	return skill.DefaultAssetMode(rel)
}

func filePlan(read Reader, target config.Target, path string, content []byte, mode os.FileMode) File {
	plan := File{Target: target.Type, Path: path, Content: content, Action: ActionCreate, Mode: mode}
	previous, err := read(path)
	switch {
	case err == nil:
		plan.Previous = previous
		plan.Action = ActionUpdate
		if string(previous) == string(content) {
			plan.Action = ActionSkip
			plan.Detail = "already up to date"
		}
	case os.IsNotExist(err):
		// A genuine create: nothing to preserve.
	default:
		// Any other read failure (a permission bit, a directory where a file is
		// expected) means the plan cannot see what it would replace. Treating
		// that as "the file does not exist" is how a compile used to overwrite an
		// unreadable AGENTS.md with a single fenced block and lose the rest.
		plan.Action = ActionRefuse
		plan.Content = nil
		plan.Detail = fmt.Sprintf("cannot read %s: %v", path, err)
	}
	return plan
}

// symlinkPolicies is the closed set a config may name. An unknown value is a
// config error rather than a silent default: the values decide whether this
// binary writes through a link into another tool's tree.
var symlinkPolicies = map[string]bool{
	"":                  true,
	"skip_with_warning": true,
	"follow_canonical":  true,
	"copy_detach":       true,
}

// ValidSymlinkPolicy reports whether a configured policy name is understood.
func ValidSymlinkPolicy(policy string) bool { return symlinkPolicies[policy] }

// symlinkDecision answers what to do with a skill directory that is a symlink.
// A non-empty resolved path means "the link already is our canonical copy", and
// an error means "leave it alone". Skipping is the fallback for every case the
// policy does not explicitly cover, because the alternative is writing through a
// link into a directory this run does not manage.
func symlinkDecision(dir, policy string) (resolved string, err error) {
	target, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	inside := canonicalRoot(target)
	switch policy {
	case "copy_detach":
		return "", nil
	case "follow_canonical":
		if inside {
			return target, nil
		}
		return "", fmt.Errorf("%s is outside canonical/", target)
	default: // skip_with_warning
		return "", fmt.Errorf("symlink_policy is skip_with_warning")
	}
}

// canonicalRoot reports whether a resolved path lives under a canonical/ tree.
// It matches on the directory name rather than on a home passed in, because the
// compiler is given a target, not a home, and a `<home>/canonical/...` path is the
// only shape collider ever creates.
func canonicalRoot(path string) bool {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == "canonical" {
			return true
		}
	}
	return false
}

func policyOf(target config.Target) string {
	if target.SymlinkPolicy == "" {
		return "skip_with_warning"
	}
	return target.SymlinkPolicy
}

// truncateTokens cuts on a line boundary so a fenced summary never ends mid-rule.
func truncateTokens(body string, budget int) string {
	if countTokens(body) <= budget {
		return body
	}
	lines := strings.Split(body, "\n")
	var kept []string
	used := 0
	for _, line := range lines {
		cost := countTokens(line)
		if used+cost > budget {
			break
		}
		kept = append(kept, line)
		used += cost
	}
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}
	if len(kept) == 0 {
		return "…"
	}
	return strings.Join(kept, "\n") + "\n\n…（超出常驻上下文预算，完整规则见 canonical/）"
}

func countTokens(text string) int {
	runes := []rune(text)
	cjk := 0
	for _, r := range runes {
		if r >= 0x4e00 && r <= 0x9fff {
			cjk++
		}
	}
	return cjk*3/2 + (len(runes)-cjk)/4 + 1
}

func hashOf(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}

// PendingDrift counts the files a compile would actually write for one skill.
//
// `collider status` prints this number and tells the reader to run `collider apply`;
// apply then decides whether it has anything to do by counting the same thing. Two
// copies of that count drift apart the moment one of them changes its mind about a
// plan action — which is exactly how five other defects in this repo were born — so
// both now ask this one function.
func PendingDrift(entry skill.Skill, targets []config.ResolvedTarget) (int, error) {
	drift := 0
	for _, target := range targets {
		plans, err := Plan(entry, target)
		if err != nil {
			return 0, err
		}
		for _, plan := range plans {
			switch plan.Action {
			case ActionSkip, ActionRefuse:
				// A refusal is not pending work: apply names it when it tries, and
				// counting it here would report a fixable number that no run can fix.
			default:
				drift++
			}
		}
	}
	return drift, nil
}
