// Package contribute turns one locally verified collision into a pull request a
// teammate can review without ever seeing the conversation it came from.
//
// The rule the design fixes (需求规格:613) is narrow on purpose: a team
// PR carries the abstract rule and an abstracted root cause, never the evidence.
// Verbatim quotes, thread ids, project names and space ids are exactly what would
// leak a colleague's real session into a public repository, so this package
// refuses to emit a contribution that still contains one instead of trying to
// scrub it afterwards.
package contribute

import (
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/redact"
)

// Entry is one contribution ready to be written under a repository.
type Entry struct {
	// Dir is the path relative to the output root: <skill>.
	Dir string `json:"dir"`
	// PatchFile and BodyFile are the two artifacts a contributor attaches.
	PatchFile string `json:"patch_file"`
	BodyFile  string `json:"body_file"`
	// Patch is the unified diff against the upstream base.
	Patch string `json:"patch"`
	// Applicable reports whether Patch is a real unified diff (`git apply` can
	// consume it) or only a summary of what changed.
	Applicable bool `json:"applicable"`
	// Body is the pull request description, already free of evidence.
	Body string `json:"body"`
	// Patched is the skill body after the patch: what a PR commits as SKILL.md.
	// The local preserve blocks are already stripped, so this is the exact
	// public body — the one `Commit` writes and `audit` reads.
	Patched string `json:"-"`
}

// Options narrows what a contribution may say.
type Options struct {
	// RepoURL, when set, is written into the body as the upstream the patch
	// targets. It is the repository the contributor will open the PR against.
	RepoURL string
}

// Build renders the artifacts for one accepted collision.
//
// base is the pre-patch content of the skill. When it is available the patch is a
// real unified diff a maintainer can apply; when it is not, the patch falls back
// to the display diff and says so, because a patch that silently is not a patch
// is worse than a label.
//
// The cluster summaries are deliberately not copied: a Stage 1 summary is written
// by a model that has read the transcript, and models quote. Only the frozen
// vocabulary (category, tech stack, counts) survives into the body.
func Build(report collide.Report, item collide.Accepted, base string, opts Options) (Entry, error) {
	if item.CollisionType == "new_rule" {
		// A new_rule diff is a project AGENTS.md/CLAUDE.md diff, not an upstream
		// skill patch. Contributing it would publish the user's own rules file.
		return Entry{}, fmt.Errorf("%s: new_rule proposals are local rules-file changes and cannot be contributed upstream", item.SkillName)
	}
	if item.SkillName == "" {
		return Entry{}, fmt.Errorf("collision has no skill name")
	}
	if strings.TrimSpace(item.Diff) == "" {
		return Entry{}, fmt.Errorf("%s: the collision carries no diff, so there is nothing to propose", item.SkillName)
	}

	// The preserve blocks are the only part of a local skill that is guaranteed to
	// be private (paths, internal hosts, tooling choices), and the commit writes
	// `entry.Patched` verbatim, so they leave before anything is rendered: the
	// diff, the audit and the commit then all describe the same public body.
	item.Patched = stripPreserve(item.Patched)
	base = stripPreserve(base)

	clusters := clustersFor(report, item)
	patchText, applicable := renderPatch(base, item)
	entry := Entry{
		Dir:        item.SkillName,
		PatchFile:  "SKILL.patch",
		BodyFile:   "PULL_REQUEST.md",
		Patch:      patchText,
		Applicable: applicable,
		Body:       body(item, clusters, opts, applicable),
		Patched:    item.Patched,
	}
	// Refuse rather than scrub: a body that still names a thread or quotes a turn
	// is not a smaller contribution, it is a leak with a template around it.
	if err := audit(entry, report, item); err != nil {
		return Entry{}, err
	}
	return entry, nil
}

// BuildAll renders every accepted collision of a report.
func BuildAll(report collide.Report, base func(collide.Accepted) string, opts Options) ([]Entry, error) {
	entries := make([]Entry, 0, len(report.Accepted))
	for _, item := range report.Accepted {
		entry, err := Build(report, item, base(item), opts)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// clustersFor finds the clusters this collision cited.
func clustersFor(report collide.Report, item collide.Accepted) []collide.Cluster {
	wanted := map[string]bool{}
	for _, ref := range item.EvidenceRefs {
		if ref.ClusterID != "" {
			wanted[ref.ClusterID] = true
		}
	}
	var out []collide.Cluster
	for _, cluster := range report.Clusters {
		if wanted[cluster.ClusterID] {
			out = append(out, cluster)
		}
	}
	return out
}

// renderPatch prefers a real unified diff. The applicability flag travels with it
// so the body can tell the maintainer which one they are looking at.
func renderPatch(base string, item collide.Accepted) (string, bool) {
	if base != "" && item.Patched != "" {
		if diff := patch.UnifiedDiff("SKILL.md", base, item.Patched); diff != "" {
			return diff, true
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# memory-collider: base=%s collision=%s\n", shortHash(item.BaseHash), item.CollisionType)
	b.WriteString("# This is a summary diff, not an applicable patch: the pre-patch body was not\n")
	b.WriteString("# available when it was written. Apply the rule by hand, or re-run\n")
	b.WriteString("# `collider contribute` where the base snapshot still exists.\n")
	b.WriteString(item.Diff)
	return b.String(), false
}

// body writes the pull request description from the frozen vocabulary only.
func body(item collide.Accepted, clusters []collide.Cluster, opts Options, applicable bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## %s: %s\n\n", item.SkillName, headline(item.CollisionType))
	if opts.RepoURL != "" {
		fmt.Fprintf(&b, "Target repository: %s\n\n", opts.RepoURL)
	}

	b.WriteString("### Root cause\n\n")
	b.WriteString(rootCause(item, clusters))
	b.WriteString("\n### Proposed change\n\n")
	if applicable {
		// The pull request commits the patched SKILL.md itself; the attached
		// .patch exists for a maintainer who prefers to apply it by hand. The body
		// must not prescribe one transport, because it travels with both.
		b.WriteString("The patched `SKILL.md` is committed on this branch; the same change is attached as `SKILL.patch` against the pinned base.\n\n")
		b.WriteString("```diff\n")
		b.WriteString(strings.TrimRight(item.Diff, "\n"))
		b.WriteString("\n```\n\n")
	} else {
		b.WriteString("The attached `SKILL.patch` is a **summary diff, not applicable**: the pre-patch body was not on disk when this was generated. Copy the rule by hand.\n\n")
		b.WriteString("```diff\n")
		b.WriteString(strings.TrimRight(item.Diff, "\n"))
		b.WriteString("\n```\n\n")
	}

	b.WriteString("### How this was found\n\n")
	b.WriteString(findingNote(item, clusters))

	b.WriteString("\n### Reviewer checklist\n\n")
	b.WriteString("- [ ] The rule reads as guidance for a general codebase, not one project's layout.\n")
	b.WriteString("- [ ] The rule would have stopped the described failure, not merely described it.\n")
	b.WriteString("- [ ] No conversation excerpts, thread identifiers or internal hostnames appear.\n")
	b.WriteString("\n---\n\nGenerated by Memory Collider from a locally verified collision. Evidence is withheld on purpose: the reviewed rule is what travels, not the session it came from.\n")
	return b.String()
}

// headline names the change in vocabulary a reviewer already knows.
func headline(collisionType string) string {
	switch collisionType {
	case "missing_guardrail":
		return "add the missing guardrail"
	case "trigger_mismatch":
		return "fix when the rule applies"
	case "local_conflict":
		return "resolve a conflicting rule"
	case "upstream_upgrade":
		return "adopt the upstream evolution"
	case "adopt_upstream":
		return "adopt this upstream rule locally"
	case "rule_bloat_prune":
		return "prune a rule that is buried"
	}
	return collisionType
}

// rootCause is the abstracted why: the category, the stack, the counts. Never the
// sentences the agent or the user wrote.
func rootCause(item collide.Accepted, clusters []collide.Cluster) string {
	var parts []string
	if rationale := cleanRationale(item.Rationale); rationale != "" {
		parts = append(parts, rationale)
	}
	for _, cluster := range clusters {
		line := fmt.Sprintf("A session showed repeated `%s` friction", cluster.FrictionCategory)
		if len(cluster.TechStack) > 0 {
			line += " in " + strings.Join(cluster.TechStack, ", ")
		}
		if cluster.Occurrences > 1 {
			line += fmt.Sprintf(" (%d occurrences)", cluster.Occurrences)
		}
		if errors := toolErrors(cluster); errors > 0 {
			line += fmt.Sprintf(", across %d failing tool call(s)", errors)
		}
		parts = append(parts, line+".")
	}
	if len(parts) == 0 {
		parts = append(parts, "A session showed friction this skill had no rule for.")
	}
	return strings.Join(parts, "\n\n") + "\n"
}

func findingNote(item collide.Accepted, clusters []collide.Cluster) string {
	var categories []string
	seen := map[string]bool{}
	for _, cluster := range clusters {
		if cluster.FrictionCategory == "" || seen[cluster.FrictionCategory] {
			continue
		}
		seen[cluster.FrictionCategory] = true
		categories = append(categories, cluster.FrictionCategory)
	}
	sort.Strings(categories)

	var b strings.Builder
	fmt.Fprintf(&b, "Classified as `%s` with confidence %.2f by comparing this skill's upstream copy against its local copy.\n", item.CollisionType, item.Confidence)
	if len(categories) > 0 {
		fmt.Fprintf(&b, "Friction categories observed: %s.\n", strings.Join(categories, ", "))
	}
	fmt.Fprintf(&b, "%d cited transcript(s) were verified locally; their contents are not included.\n", len(item.EvidenceRefs))
	return b.String()
}

// cleanRationale keeps the model's prose only when it carries none of the shapes
// that would drag a session into a public repo.
func cleanRationale(rationale string) string {
	text := strings.TrimSpace(rationale)
	if text == "" || len([]rune(text)) > 400 {
		return ""
	}
	lower := strings.ToLower(text)
	for _, banned := range []string{"\"", "“", "”", "http://", "https://", "thread", "session ", "message"} {
		if strings.Contains(lower, banned) {
			return ""
		}
	}
	// The prose is a model's summary, so it can carry a key or an internal host
	// the shape checks above never looked for. Masking it would publish a
	// placeholder; dropping the sentence keeps the rule and the reason.
	if _, stats := redact.RedactL1(text); stats.Total() > 0 {
		return ""
	}
	return text
}

func toolErrors(cluster collide.Cluster) int {
	total := 0
	for _, evidence := range cluster.Evidences {
		if evidence.ToolErrorCount > total {
			total = evidence.ToolErrorCount
		}
	}
	return total
}

// audit refuses a contribution that still contains anything tied to a real
// session: quotes, thread ids, project hints and space ids all count.
//
// The haystack is the whole contribution, not just the review artifacts:
// `Commit` writes `entry.Patched` into the upstream repository, so a private
// value that survives there is exactly as public as one in the body.
func audit(entry Entry, report collide.Report, item collide.Accepted) error {
	// The scan covers the final text: `entry.Patched` is exactly what Commit writes
	// into the upstream repository, so it is as public as the body.
	text := entry.Patch + "\n" + entry.Patched + "\n" + entry.Body
	haystack := strings.ToLower(text)

	var needles []string
	for _, cluster := range report.Clusters {
		addNeedle(&needles, cluster.SpaceID)
		addNeedle(&needles, cluster.ProjectHint)
		for _, evidence := range cluster.Evidences {
			addNeedle(&needles, evidence.ThreadID)
			addNeedle(&needles, evidence.VerbatimQuote)
		}
	}
	for _, ref := range item.EvidenceRefs {
		addNeedle(&needles, ref.ThreadID)
		addNeedle(&needles, ref.VerbatimQuote)
	}

	for _, needle := range needles {
		if strings.Contains(haystack, needle) {
			return fmt.Errorf("%s: the contribution still contains %q; a team PR carries the rule, never the session", item.SkillName, shorten(needle))
		}
	}

	// The rules above only know the ids this report happens to name; a secret that
	// arrived with the skill body itself has no needle. L1 is the same gate every
	// outbound byte passes, so run it here rather than trust the template.
	if _, stats := redact.RedactL1(text); stats.Total() > 0 {
		return fmt.Errorf("%s: the contribution carries a credential or internal address (%d match(es)); L1 redaction masks it, and a masked secret is not a rule. Remove it from the skill body and rebuild", item.SkillName, stats.Total())
	}
	return nil
}

// addNeedle records one value that must not survive into the contribution.
//
// The threshold is 3 runes, not 8: space ids, project directories and Chinese
// quotes are routinely short, and the old floor let every one of them through.
// Matching is case-insensitive, and a path also contributes its last segment,
// because "/Users/dev/work/AcmeSecret" leaks the directory name without ever
// appearing as the project hint verbatim.
func addNeedle(needles *[]string, value string) {
	value = strings.TrimSpace(value)
	if len([]rune(value)) < 3 {
		return
	}
	*needles = append(*needles, strings.ToLower(value))
	if base := path.Base(strings.ReplaceAll(value, `\`, "/")); base != value {
		if len([]rune(base)) >= 3 {
			*needles = append(*needles, strings.ToLower(base))
		}
	}
}

// stripPreserve removes the local `<!-- memory-collider:preserve -->` blocks from a
// skill body.
//
// They hold the one part of a local skill that is guaranteed private — paths,
// internal hosts, tooling choices — and `Commit` writes the patched body verbatim,
// so keeping them would publish them. The markers go with the content: a body that
// still carried them would invite a maintainer to "restore" it.
func stripPreserve(content string) string {
	if !strings.Contains(content, patch.PreserveStart) {
		return content
	}
	var b strings.Builder
	offset := 0
	for {
		startRel := strings.Index(content[offset:], patch.PreserveStart)
		if startRel < 0 {
			b.WriteString(content[offset:])
			break
		}
		start := offset + startRel
		b.WriteString(content[offset:start])
		endRel := strings.Index(content[start:], patch.PreserveEnd)
		if endRel < 0 {
			break
		}
		offset = start + endRel + len(patch.PreserveEnd)
	}
	stripped := collapseBlankLines(b.String())
	if strings.TrimSpace(stripped) == "" {
		// Nothing but local blocks: there is no public body left to propose, and an
		// empty string makes `Build` fall back to a summary diff instead of
		// diffing the whole file away.
		return ""
	}
	return strings.TrimRight(stripped, "\n") + "\n"
}

// collapseBlankLines keeps one blank line where a removed block left a run of
// them, so the published file reads like a file a person wrote.
func collapseBlankLines(text string) string {
	for strings.Contains(text, "\n\n\n") {
		text = strings.ReplaceAll(text, "\n\n\n", "\n\n")
	}
	return text
}

func shortHash(hash string) string {
	if len(hash) > 12 {
		return hash[:12]
	}
	if hash == "" {
		return "(unknown)"
	}
	return hash
}

func shorten(text string) string {
	runes := []rune(text)
	if len(runes) <= 40 {
		return text
	}
	return string(runes[:40]) + "…"
}

// Line is one rendered artifact, ready for the writer.
type Line struct {
	Path    string
	Content string
}

// Files flattens the entries into the files a contributor writes.
func Files(entries []Entry) []Line {
	var out []Line
	for _, entry := range entries {
		out = append(out, Line{Path: entry.Dir + "/" + entry.PatchFile, Content: entry.Patch})
		out = append(out, Line{Path: entry.Dir + "/" + entry.BodyFile, Content: entry.Body})
	}
	return out
}

// Count renders the number of artifacts for a dry-run message.
func Count(entries []Entry) string {
	files := 0
	for range entries {
		files += 2
	}
	return strconv.Itoa(files) + " file(s)"
}
