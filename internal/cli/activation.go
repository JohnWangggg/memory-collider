package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

// activationBudgetChars is the shared ceiling Claude Code applies to the
// activation layer: only each skill's name+description is surfaced for
// triggering decisions, and once the total across all installed skills passes
// roughly 15,000 characters the rest are silently dropped — they can never
// trigger (blog.fsck.com/2025/12/17/claude-code-skills-not-triggering,
// anthropics/claude-code#46952). Nothing else in the toolchain measures it.
const activationBudgetChars = 15000

// activationWasteChars is the per-description validity limit (compile
// ValidateFrontmatter enforces the same 1024). Beyond it the text is not only
// invalid for some harnesses but pure budget waste: listings truncate
// description+when_to_use at 1536 chars, so the tail is paid for and never read.
const activationWasteChars = 1024

// activationSkill is one SKILL.md a harness would surface, measured in the
// units the shared budget is spent in.
type activationSkill struct {
	Name   string
	Root   string // the skills directory it was found in
	Path   string
	Chars  int
	Tokens int
	// BeyondBudget marks a skill whose enumeration-order cumulative cost starts
	// past the budget: under the surfaced-order assumption it can never activate.
	BeyondBudget bool
	// Wasteful marks a description+when_to_use over the per-skill validity limit.
	Wasteful bool
}

// activationScan is the enumeration result: skills in the order the directories
// yield them, plus the warnings the symlink policy produced along the way.
type activationScan struct {
	Roots    []string
	Skills   []activationSkill
	Warnings []string
}

// activationSkillDirs are the directories a harness surfaces user-level skills
// from: every enabled claude_code/agents_standard target in the global scope.
// Project targets stay out of this list — a project skill only activates while
// the user works inside that repository, so it is measured per project instead.
func activationSkillDirs(cfg *config.Config) []activationRoot {
	var roots []activationRoot
	seen := map[string]bool{}
	for _, target := range activeTargets(cfg) {
		if target.Scope != "global" {
			continue
		}
		if target.Type != "claude_code" && target.Type != "agents_standard" {
			continue
		}
		path := target.Resolved().Path
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		roots = append(roots, activationRoot{Dir: path, Policy: target.SymlinkPolicy})
	}
	return roots
}

type activationRoot struct {
	Dir    string
	Policy string
}

// scanActivationSkills enumerates what the harness surfaces, read-only. The
// ordering inside one directory is the os.ReadDir order (sorted by name); the
// real surfacing order is platform-internal, which is why the report states the
// assumption rather than pretending to know it.
func scanActivationSkills(roots []activationRoot) activationScan {
	var scan activationScan
	for _, root := range roots {
		scan.Roots = append(scan.Roots, root.Dir)
		entries, err := os.ReadDir(root.Dir)
		if err != nil {
			if !os.IsNotExist(err) {
				scan.Warnings = append(scan.Warnings, fmt.Sprintf("%s: unreadable (%v)", root.Dir, err))
			}
			continue
		}
		for _, entry := range entries {
			dir := filepath.Join(root.Dir, entry.Name())
			if entry.Type()&os.ModeSymlink != 0 {
				include, warning := activationSymlinkDecision(dir, root.Policy)
				if warning != "" {
					scan.Warnings = append(scan.Warnings, warning)
				}
				if !include {
					continue
				}
			} else if !entry.IsDir() {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
			if err != nil {
				continue
			}
			meta, _, err := skill.Parse(string(raw))
			if err != nil {
				scan.Warnings = append(scan.Warnings, fmt.Sprintf("%s: %v", dir, err))
				continue
			}
			name := meta.Name
			if name == "" {
				name = entry.Name()
			}
			// The activation layer surfaces description and when_to_use as one
			// text; measuring them apart would undercount the spend.
			surfaced := meta.Description + meta.WhenToUse
			chars := len([]rune(surfaced))
			scan.Skills = append(scan.Skills, activationSkill{
				Name:     name,
				Root:     root.Dir,
				Path:     dir,
				Chars:    chars,
				Tokens:   trace.EstimateTokens(surfaced),
				Wasteful: chars > activationWasteChars,
			})
		}
	}
	// The cutoff is a property of enumeration order inside one pool, not of
	// size: a small skill surfaced early is safe, a small one surfaced past the
	// budget is dead. Pools are per directory because each harness account is
	// its own budget.
	cumulative := map[string]int{}
	for index := range scan.Skills {
		cumulative[scan.Skills[index].Root] += scan.Skills[index].Chars
		if cumulative[scan.Skills[index].Root] > activationBudgetChars {
			scan.Skills[index].BeyondBudget = true
		}
	}
	return scan
}

// activationSymlinkDecision answers what the measurement does with a symlink,
// and the answer differs from the compile-time policy on purpose: the budget
// measures what the harness actually surfaces, and harnesses follow symlinks.
// skip_with_warning governs WRITES — applying it to measurement undercounts
// reality, which is the one thing a measurement may never do. The warning now
// means the opposite direction: collider would not write here, but the skill is
// still spending activation budget.
func activationSymlinkDecision(dir, policy string) (include bool, warning string) {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false, fmt.Sprintf("%s: dangling symlink, skipped", dir)
	}
	if policy == "skip_with_warning" || policy == "" {
		return true, fmt.Sprintf("%s: symlink to %s, measured (the harness surfaces it) but not writable under skip_with_warning", dir, resolved)
	}
	return true, ""
}

// insideCanonicalTree matches compile.canonicalRoot: the directory name is the
// marker because a home passed in would miss checkouts outside ~/.memory-collider.
func insideCanonicalTree(path string) bool {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == "canonical" {
			return true
		}
	}
	return false
}

// printActivationBudget renders the measurement per directory: the budget is
// a per-harness pool, not a global one. A skill installed into two harness
// directories is not double-counted — it really does spend budget in each pool
// it occupies. A harness that reads several directories sums their pools, and
// the report says which directories were measured so the user can do that sum.
func printActivationBudget(out io.Writer, scan activationScan) {
	if len(scan.Roots) > 0 {
		fmt.Fprintf(out, "\nScanned: %s\n", strings.Join(scan.Roots, ", "))
	}
	if len(scan.Skills) == 0 {
		fmt.Fprintln(out, "  no skills found in any scanned directory")
		for _, warning := range scan.Warnings {
			fmt.Fprintf(out, "  warning: %s\n", warning)
		}
		return
	}

	// Group by the directory each skill was found in, first-seen order: one
	// section per budget pool.
	var order []string
	byRoot := map[string][]activationSkill{}
	for _, entry := range scan.Skills {
		if _, ok := byRoot[entry.Root]; !ok {
			order = append(order, entry.Root)
		}
		byRoot[entry.Root] = append(byRoot[entry.Root], entry)
	}

	for _, root := range order {
		entries := byRoot[root]
		total, totalTokens := 0, 0
		for _, entry := range entries {
			total += entry.Chars
			totalTokens += entry.Tokens
		}
		fmt.Fprintf(out, "\n%s: %d / %d chars (~%d tokens) across %d skill(s)\n",
			root, total, activationBudgetChars, totalTokens, len(entries))

		sorted := make([]activationSkill, len(entries))
		copy(sorted, entries)
		sort.SliceStable(sorted, func(i, j int) bool {
			if sorted[i].Chars != sorted[j].Chars {
				return sorted[i].Chars > sorted[j].Chars
			}
			return sorted[i].Name < sorted[j].Name
		})
		fmt.Fprintf(out, "  %6s %6s %6s  %s\n", "chars", "tokens", "cum%", "skill")
		cumulative := 0
		for _, entry := range sorted {
			cumulative += entry.Chars
			share := 0
			if total > 0 {
				share = cumulative * 100 / total
			}
			flags := ""
			if entry.BeyondBudget {
				flags += "  [beyond budget]"
			}
			if entry.Wasteful {
				flags += "  [over 1024]"
			}
			fmt.Fprintf(out, "  %6d %6d %5d%%  %s%s\n", entry.Chars, entry.Tokens, share, entry.Name, flags)
		}

		if total > activationBudgetChars {
			var dropped []string
			for _, entry := range entries {
				if entry.BeyondBudget {
					dropped = append(dropped, entry.Name)
				}
			}
			fmt.Fprintf(out, "  OVER BUDGET by %d chars. Assuming skills surface in enumeration order, these would\n", total-activationBudgetChars)
			fmt.Fprintf(out, "  never activate: %s\n", strings.Join(dropped, ", "))
			fmt.Fprintln(out, "  NOTE: the real surfacing order is platform-internal; this ordering is an assumption.")
		} else {
			fmt.Fprintf(out, "  within budget, %d chars to spare\n", activationBudgetChars-total)
		}

		var wasteful []string
		for _, entry := range sorted {
			if entry.Wasteful {
				wasteful = append(wasteful, fmt.Sprintf("%s (%d chars)", entry.Name, entry.Chars))
			}
		}
		if len(wasteful) > 0 {
			fmt.Fprintf(out, "  wasteful descriptions (over %d chars; listings truncate at 1536): %s\n",
				activationWasteChars, strings.Join(wasteful, ", "))
		}
	}
	fmt.Fprintln(out, "\nEach directory is one budget pool; a harness reading several of them sums their cost.")
	for _, warning := range scan.Warnings {
		fmt.Fprintf(out, "  warning: %s\n", warning)
	}
}
