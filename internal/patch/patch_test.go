package patch

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sample = `---
name: database-migration-safety
description: Safe migrations
---

# Database Migration Safety

## Core Rules

- Always write a rollback plan.
- Never drop a column in the same release it was added.

## Local Constraints

<!-- memory-collider:preserve:start -->
- Use pnpm, not npm.
<!-- memory-collider:preserve:end -->
`

func TestAppendToSectionStaysInsideTheSection(t *testing.T) {
	result, err := Apply(sample, []Op{{
		Op:             "append_to_section",
		SectionHeading: "## Core Rules",
		Content:        "- Add an index before backfilling.",
	}})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !strings.Contains(result.Content, "- Never drop a column in the same release it was added.\n- Add an index before backfilling.\n") {
		t.Fatalf("appended line not at section end:\n%s", result.Content)
	}
	if strings.Contains(result.Diff, "-") && !strings.Contains(result.Diff, "+- Add an index") {
		t.Fatalf("diff missing addition:\n%s", result.Diff)
	}
}

func TestPrependToSectionPutsTextFirst(t *testing.T) {
	result, err := Apply(sample, []Op{{
		Op:             "prepend_to_section",
		SectionHeading: "## Core Rules",
		Content:        "- Confirm a backup exists.",
	}})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	index := strings.Index(result.Content, "- Confirm a backup exists.")
	first := strings.Index(result.Content, "- Always write a rollback plan.")
	if index < 0 || index > first {
		t.Fatalf("prepended text is not first in the section:\n%s", result.Content)
	}
}

func TestInsertSectionAfterKeepsLaterSectionsIntact(t *testing.T) {
	result, err := Apply(sample, []Op{{
		Op:           "insert_section_after",
		AfterHeading: "## Core Rules",
		Heading:      "## Verification",
		Content:      "- Rehearse on a copy first.",
	}})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	verification := strings.Index(result.Content, "## Verification")
	local := strings.Index(result.Content, "## Local Constraints")
	if verification < 0 || local < verification {
		t.Fatalf("new section must precede Local Constraints:\n%s", result.Content)
	}
}

func TestPreserveBlockIsUntouchable(t *testing.T) {
	for _, op := range []Op{
		{Op: "append_to_section", SectionHeading: "## Local Constraints", Content: "- Use npm."},
		{Op: "replace_block", Search: "pnpm, not npm", Replace: "npm"},
		{Op: "delete_block", Search: PreserveStart},
	} {
		if _, err := Apply(sample, []Op{op}); err == nil {
			t.Fatalf("op %+v must be rejected", op)
		}
	}
}

func TestReplaceBlockNeedsVerbatimText(t *testing.T) {
	if _, err := Apply(sample, []Op{{Op: "replace_block", Search: "Always write a plan", Replace: "x"}}); err == nil {
		t.Fatal("approximate old_text must not match")
	}
	result, err := Apply(sample, []Op{{Op: "replace_block", Search: "Always write a rollback plan.", Replace: "Always write a rollback plan and rehearse it."}})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !strings.Contains(result.Content, "and rehearse it.") {
		t.Fatalf("replacement missing:\n%s", result.Content)
	}
}

func TestUpdateFrontmatterAddsAndUpdates(t *testing.T) {
	result, err := Apply(sample, []Op{
		{Op: "update_frontmatter", Updates: map[string]any{"description": "Safe migrations: rehearsal required"}},
		{Op: "update_frontmatter", Updates: map[string]any{"version": 2}},
	})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !strings.Contains(result.Content, "description: 'Safe migrations: rehearsal required'") {
		t.Fatalf("description not quoted/updated:\n%s", result.Content)
	}
	if !strings.Contains(result.Content, "version: 2") {
		t.Fatalf("new key not added:\n%s", result.Content)
	}
	if strings.Count(result.Content, "---") < 2 {
		t.Fatalf("frontmatter delimiters damaged:\n%s", result.Content)
	}
}

func TestEmptyAndNoOpPatchesAreRefused(t *testing.T) {
	if _, err := Apply(sample, nil); err == nil {
		t.Fatal("empty patch must fail")
	}
	if _, err := Apply(sample, []Op{{Op: "delete_block", Search: "not present anywhere"}}); err == nil {
		t.Fatal("missing anchor must fail, not silently no-op")
	}
	if _, err := Apply(sample, []Op{{Op: "rewrite_everything"}}); err == nil {
		t.Fatal("unknown op must fail")
	}
}

func TestDeleteBlockCollapsesBlankRuns(t *testing.T) {
	content := "# A\n\n## B\n\n- one\n- two\n\n## C\n\ntext\n"
	result, err := Apply(content, []Op{{Op: "delete_block", Search: "- one\n- two\n"}})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if strings.Contains(result.Content, "\n\n\n") {
		t.Fatalf("blank runs not collapsed:\n%q", result.Content)
	}
}

func TestDuplicateInsertionIsRefused(t *testing.T) {
	if _, err := Apply(sample, []Op{{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- Always write a rollback plan."}}); err == nil {
		t.Fatal("re-adding an existing rule must fail instead of duplicating it")
	}
	if _, err := Apply(sample, []Op{{Op: "insert_section_after", SectionHeading: "## Core Rules", Content: "## Local Constraints\n\n<!-- memory-collider:preserve:start -->"}}); err == nil {
		t.Fatal("re-adding an existing section must fail")
	}
}

func TestHashDetectsDrift(t *testing.T) {
	if Hash(sample) == Hash(sample+"x") {
		t.Fatal("hash must change with content")
	}
}

// The prompt in stage2_collider.md is the contract a model answers. These are
// its literal keys; if a Go field name drifts, every reply becomes an empty op
// and the whole run's patches are rejected as patch_apply_failed.
func TestPromptContractKeysDecodeAndApply(t *testing.T) {
	raw := `[
	  {"op": "append_to_section", "file": "SKILL.md", "section_heading": "## Core Rules", "content": "- Read the dump first."},
	  {"op": "replace_block", "file": "SKILL.md", "search": "Always write a rollback plan.", "replace": "Always write a rollback plan and rehearse it twice."},
	  {"op": "update_frontmatter", "file": "SKILL.md", "updates": {"description": "Rehearse: twice", "globs": ["**/*.sql"]}}
	]`
	var ops []Op
	if err := json.Unmarshal([]byte(raw), &ops); err != nil {
		t.Fatalf("decode: %v", err)
	}
	result, err := Apply(sample, ops)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	for _, needle := range []string{"- Read the dump first.", "rehearse it twice.", `globs: ["**/*.sql"]`} {
		if !strings.Contains(result.Content, needle) {
			t.Fatalf("missing %q:\n%s", needle, result.Content)
		}
	}
}

func TestOpNamingAnotherFileIsRefused(t *testing.T) {
	_, err := Apply(sample, []Op{{Op: "append_to_section", File: "OTHER.md", SectionHeading: "## Core Rules", Content: "- x"}})
	if err == nil || !strings.Contains(err.Error(), "unsupported file") {
		t.Fatalf("err = %v", err)
	}
}

// A preserve block that carries a sub-heading used to look like a section
// boundary: the insert landed inside the block, no marker moved, and the marker
// count was still balanced.
func TestInsertSectionAfterCannotLandInsideAPreserveBlock(t *testing.T) {
	content := sample[:strings.Index(sample, "<!-- memory-collider:preserve:start -->")] +
		"<!-- memory-collider:preserve:start -->\n- Use pnpm, not npm.\n\n### Local Env\n- Node 22.\n\n### Still Local\n- Docker 24.\n<!-- memory-collider:preserve:end -->\n"
	// The anchor's section runs to the next heading of the same depth, and that
	// heading sits inside the block.
	_, err := Apply(content, []Op{{
		Op:           "insert_section_after",
		AfterHeading: "### Local Env",
		Heading:      "### Verification",
		Content:      "- Rehearse on a copy first.",
	}})
	if err == nil {
		t.Fatal("inserting after a section whose end falls inside a preserve block must be rejected")
	}
	if !strings.Contains(err.Error(), "preserve block") {
		t.Fatalf("err = %v", err)
	}
}

// The whole point of the markers is byte-for-byte preservation, so a block whose
// content changed has to fail even when the marker count is unchanged.
func TestPreserveCheckComparesContentNotCounts(t *testing.T) {
	base := "<!-- memory-collider:preserve:start -->\n- Use pnpm.\n<!-- memory-collider:preserve:end -->\n"
	after := "<!-- memory-collider:preserve:start -->\n- Use npm.\n<!-- memory-collider:preserve:end -->\n"
	if err := checkPreserveIntact(base, after); err == nil {
		t.Fatal("a rewritten preserve block must be rejected")
	}
	if err := checkPreserveIntact(base, base+"\n## More\n"); err != nil {
		t.Fatalf("content outside the block must stay patchable: %v", err)
	}
}

func TestCreateFileRefusesToOverwriteAnExistingSkill(t *testing.T) {
	_, err := Apply(sample, []Op{{Op: "create_file", Content: "# Brand New\n"}})
	if err == nil {
		t.Fatal("create_file on an existing skill must fail instead of overwriting it")
	}
	for _, needle := range []string{"replace_block", "insert_section_after"} {
		if !strings.Contains(err.Error(), needle) {
			t.Fatalf("err = %v; it must name %s as the op to use", err, needle)
		}
	}
	result, err := Apply("", []Op{{Op: "create_file", Content: "# Brand New\n"}})
	if err != nil {
		t.Fatalf("create_file on an empty base must work: %v", err)
	}
	if result.Content != "# Brand New\n" {
		t.Fatalf("content = %q", result.Content)
	}
}

func TestReplaceBlockNeedsAUniqueMatch(t *testing.T) {
	content := "## Core Rules\n\n- Run the tests.\n\n## Verification\n\n- Run the tests.\n"
	_, err := Apply(content, []Op{{Op: "replace_block", Search: "- Run the tests.", Replace: "- Run the tests twice."}})
	if err == nil {
		t.Fatal("a search text matching twice must be rejected: the wrong copy could be rewritten")
	}
	if !strings.Contains(err.Error(), "2 places") {
		t.Fatalf("err = %v", err)
	}
	if _, err := Apply(content, []Op{{Op: "delete_block", Search: "- Run the tests."}}); err == nil {
		t.Fatal("delete_block must apply the same uniqueness rule")
	}
}

// A bash sample is full of `# comment` lines. Reading one as a heading cut the
// section short, so appends landed before the code block instead of after it.
func TestSectionScanIgnoresCommentsInsideCodeFences(t *testing.T) {
	content := "## Core Rules\n\n- Rule one.\n\n" +
		"```bash\n# install deps\nmake build\n```\n\n" +
		"- Rule two.\n\n## Next Section\n\n- Later.\n"
	result, err := Apply(content, []Op{{
		Op:             "append_to_section",
		SectionHeading: "## Core Rules",
		Content:        "- Rule three.",
	}})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	two := strings.Index(result.Content, "- Rule two.")
	three := strings.Index(result.Content, "- Rule three.")
	next := strings.Index(result.Content, "## Next Section")
	if two < 0 || three < two || next < three {
		t.Fatalf("append must follow the last rule of the section:\n%s", result.Content)
	}
}

func TestFrontmatterKeepsDollarSignsLiteral(t *testing.T) {
	content := "---\nname: shell-notes\ndescription: Old\n---\n\n# Shell Notes\n"
	result, err := Apply(content, []Op{{Op: "update_frontmatter", Updates: map[string]any{
		"description": "Uses $PATH and $0 in prompts",
	}}})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !strings.Contains(result.Content, "Uses $PATH and $0 in prompts") {
		t.Fatalf("$ expressions were expanded away:\n%s", result.Content)
	}
}

func TestFrontmatterReplacesAMultiLineValueWhole(t *testing.T) {
	content := "---\nname: multi\ndescription: |\n  first line\n  second line\n---\n\n# Multi\n"
	result, err := Apply(content, []Op{{Op: "update_frontmatter", Updates: map[string]any{
		"description": "one line now",
	}}})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if strings.Contains(result.Content, "first line") || strings.Contains(result.Content, "second line") {
		t.Fatalf("old value continuation lines were left behind:\n%s", result.Content)
	}
	if !strings.Contains(result.Content, "description: one line now\n") {
		t.Fatalf("value not written:\n%s", result.Content)
	}
}

// Two ops far apart used to be rendered as one hunk that marked every line
// between them as removed and re-added, so a reader (and golden, which inspects
// added lines) saw untouched rules as new text.
func TestDiffKeepsUnchangedLinesBetweenOpsUnmarked(t *testing.T) {
	content := "## Core Rules\n\n- Rule.\n\n## Middle\n\n- Unchanged one.\n- Unchanged two.\n- Unchanged three.\n- Unchanged four.\n\n## Later\n\n- Last rule.\n"
	result, err := Apply(content, []Op{
		{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- Added first."},
		{Op: "append_to_section", SectionHeading: "## Later", Content: "- Added last."},
	})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	for _, line := range strings.Split(result.Diff, "\n") {
		if strings.HasPrefix(line, "-") || strings.HasPrefix(line, "+") {
			if strings.Contains(line, "Unchanged") {
				t.Fatalf("untouched line rendered as changed: %q\n%s", line, result.Diff)
			}
		}
	}
	if strings.Count(result.Diff, "@@ -") != 2 {
		t.Fatalf("expected two hunks (changes are far apart):\n%s", result.Diff)
	}
	assertGitApplies(t, content, result.Content)
}

// A skill created from nothing has no old side; `--- a/SKILL.md` there is a patch
// git refuses, so the diff has to name /dev/null.
func TestDiffForANewFileNamesDevNull(t *testing.T) {
	diff := Diff("", "# Brand New\n")
	if !strings.HasPrefix(diff, "--- /dev/null\n") || !strings.Contains(diff, "+++ b/SKILL.md\n") {
		t.Fatalf("diff = %q", diff)
	}
	// A new-file patch only applies where the file does not exist yet, so this
	// case cannot reuse assertGitApplies.
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "p.patch"), []byte(diff), 0o644); err != nil {
		t.Fatalf("write patch: %v", err)
	}
	mustGit(t, dir, "apply", "p.patch")
	got, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		t.Fatalf("read result: %v", err)
	}
	if string(got) != "# Brand New\n" {
		t.Fatalf("applied content = %q", got)
	}
}
