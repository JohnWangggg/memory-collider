package patch

import (
	"strings"
	"testing"
)

// A skill is its body plus the reference documents it links to. Splitting a
// too-long SKILL.md is the edit the docs promise, and it used to be refused
// because guardFile only accepted SKILL.md.
func TestCreateFileMayAddAReferenceDocument(t *testing.T) {
	base := sample
	result, err := Apply(base, []Op{
		{Op: "create_file", File: "references/debugging.md", Content: "# Debugging\n\n- read the error\n"},
	})
	if err != nil {
		t.Fatalf("create_file in references/: %v", err)
	}
	if result.Content != base {
		t.Fatalf("the skill body must be untouched, got %q", result.Content)
	}
	got := result.Files["references/debugging.md"]
	if !strings.Contains(got, "read the error") {
		t.Fatalf("companion missing: %v", result.Files)
	}
	if !strings.Contains(result.Diff, "references/debugging.md") {
		t.Fatalf("the reviewer cannot see the new file in the diff:\n%s", result.Diff)
	}
}

// The reference document is a document, not a place to install code: `scripts/`
// goes through the compile-time approval gate, so a patch must not reach it.
func TestCreateFileOutsideReferencesIsRefused(t *testing.T) {
	for _, name := range []string{
		"scripts/check.sh",
		"references/../scripts/check.sh",
		"references/a/b.md",
		"references/notes.txt",
		"references/",
		"other/notes.md",
	} {
		_, err := Apply(sample, []Op{{Op: "create_file", File: name, Content: "x\n"}})
		if err == nil {
			t.Fatalf("%q must be refused", name)
		}
	}
}

// Only create_file applies to a companion. An edit would need the file's bytes
// and a hash for the optimistic lock; refusing is honest, half-doing it is not.
func TestEditingACompanionFileIsRefused(t *testing.T) {
	_, err := Apply(sample, []Op{{Op: "replace_block", File: "references/debugging.md", Search: "a", Replace: "b"}})
	if err == nil || !strings.Contains(err.Error(), "created, not edited") {
		t.Fatalf("want a refusal naming the limitation, got %v", err)
	}
}

func TestCreateFileForOneCompanionTwiceIsRefused(t *testing.T) {
	_, err := Apply(sample, []Op{
		{Op: "create_file", File: "references/a.md", Content: "one\n"},
		{Op: "create_file", File: "references/a.md", Content: "two\n"},
	})
	if err == nil {
		t.Fatal("two create_file ops for one path must be refused")
	}
}

// `## Local Overrides` is the second documented spelling of a protected zone.
// Without it a user who wrote the heading instead of the markers got no
// protection at all: the patch edited their local rules and reported success.
func TestALocalOverridesSectionIsProtectedLikeAMarkerBlock(t *testing.T) {
	base := sample + "\n## Local Overrides\n\n- use uv, never pip\n"
	_, err := Apply(base, []Op{
		{Op: "append_to_section", SectionHeading: "Local Overrides", Content: "- and never poetry\n"},
	})
	if err == nil {
		t.Fatal("appending inside ## Local Overrides must be refused")
	}
	if !strings.Contains(err.Error(), "preserve") {
		t.Fatalf("want a preserve refusal, got %v", err)
	}
}

func TestASubHeadingInsideLocalOverridesIsNotAnEscapeHatch(t *testing.T) {
	base := sample + "\n## Local Overrides\n\n### Environment\n\n- use uv\n"
	_, err := Apply(base, []Op{
		{Op: "insert_section_after", AfterHeading: "Environment", Heading: "Extras", Content: "- never pip\n"},
	})
	if err == nil {
		t.Fatal("inserting after a heading inside ## Local Overrides must be refused")
	}
}

// Adding the section is not editing a protected zone: it declares a new one, and
// the patch that recommends it has to be able to land.
func TestInsertingANewLocalOverridesSectionIsAllowed(t *testing.T) {
	result, err := Apply(sample, []Op{
		{Op: "append_to_section", SectionHeading: "Core Rules", Content: "- State the hypothesis before changing code.\n"},
	})
	if err != nil {
		t.Fatalf("appending to an unprotected section must work: %v", err)
	}
	if PreservedBlocks(result.Content) == nil && !strings.Contains(result.Content, "hypothesis") {
		t.Fatalf("the patch did not land:\n%s", result.Content)
	}
	next, err := Apply(result.Content, []Op{
		{Op: "insert_section_after", AfterHeading: "Core Rules", Heading: "Local Overrides", Content: "- use uv\n"},
	})
	if err != nil {
		t.Fatalf("adding a new protected section must be allowed: %v", err)
	}
	if _, err := Apply(next.Content, []Op{
		{Op: "append_to_section", SectionHeading: "Local Overrides", Content: "- never pip\n"},
	}); err == nil {
		t.Fatal("the new section must be protected from the next patch")
	}
}

// A heading inside a fenced block is sample code, not a section: reading one as
// a protected zone would lock a random part of the skill.
func TestAFencedLocalOverridesHeadingIsNotAZone(t *testing.T) {
	base := sample + "\n## Examples\n\n```markdown\n## Local Overrides\n- use uv\n```\n"
	if spans := overrideSpans(base); len(spans) != 0 {
		t.Fatalf("a fenced heading must not open a zone, got %v", spans)
	}
}

func TestOverrideHeadingAcceptsBothSpellings(t *testing.T) {
	for _, heading := range []string{"## Local Overrides", "### local overrides:", "## 本地覆盖", "## 本地覆盖："} {
		base := sample + "\n" + heading + "\n\n- use uv\n"
		if spans := overrideSpans(base); len(spans) == 0 {
			t.Fatalf("%q did not open a zone", heading)
		}
	}
}
