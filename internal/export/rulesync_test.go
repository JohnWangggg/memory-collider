package export

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/skill"

	"github.com/johnwangggg/memory-collider/internal/testutil"
)

const rulesyncSource = `---
name: demo-skill
description: Demo skill for export
tags: [demo]
---

# Demo Skill

Read references/checklist.md first.
`

func sampleSkill(t *testing.T, name string) skill.Skill {
	t.Helper()
	meta, body, err := skill.Parse(strings.Replace(rulesyncSource, "demo-skill", name, 1))
	if err != nil {
		t.Fatal(err)
	}
	return skill.Skill{
		Name:        name,
		Scope:       "global",
		Base:        strings.Replace(rulesyncSource, "demo-skill", name, 1),
		Body:        body,
		Description: meta.Description,
		Tags:        meta.Tags,
		Assets:      skill.AssetSet{"references/checklist.md": {Body: "- tick\n", Mode: 0o644}},
	}
}

// rulesync only reads .rulesync/skills/<name>/SKILL.md with `targets` in the
// frontmatter; a bare Agent Skills file is skipped silently, so the export has
// to add that key itself.
func TestWriteRulesyncAddsTargetsAndCompanionFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".rulesync")
	written, err := WriteRulesync(dir, []skill.Skill{sampleSkill(t, "demo-skill")}, false)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	want := []string{
		filepath.Join(dir, "skills", "demo-skill", "SKILL.md"),
		filepath.Join(dir, "skills", "demo-skill", "references", "checklist.md"),
	}
	if len(written) != len(want) {
		t.Fatalf("written = %v", written)
	}
	for _, path := range want {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("missing %s: %v", path, err)
		}
	}
	body, err := os.ReadFile(want[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `targets: ["*"]`) {
		t.Fatalf("targets missing:\n%s", body)
	}
	if !strings.Contains(string(body), "# Demo Skill") {
		t.Fatalf("body lost:\n%s", body)
	}
	info, err := os.Stat(want[0])
	if err != nil {
		t.Fatal(err)
	}
	testutil.ExpectMode(t, info, 0o644)
}

func TestWriteRulesyncIsIdempotentAndDryRunWritesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".rulesync")
	first, err := WriteRulesync(dir, []skill.Skill{sampleSkill(t, "demo-skill")}, false)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(first[0])
	if err != nil {
		t.Fatal(err)
	}
	second, err := WriteRulesync(dir, []skill.Skill{sampleSkill(t, "demo-skill")}, false)
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(second[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("second write changed the file:\n%s\n---\n%s", before, after)
	}

	dry := filepath.Join(t.TempDir(), ".rulesync")
	planned, err := WriteRulesync(dry, []skill.Skill{sampleSkill(t, "demo-skill")}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(planned) == 0 {
		t.Fatal("dry run planned nothing")
	}
	if _, err := os.Stat(planned[0]); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote %s", planned[0])
	}
}

func TestWriteRulesyncRejectsUnsafeNames(t *testing.T) {
	for _, name := range []string{"../escape", "a/b", ".hidden", "  "} {
		entry := skill.Skill{Name: name, Base: rulesyncSource}
		if _, err := WriteRulesync(t.TempDir(), []skill.Skill{entry}, true); err == nil {
			t.Fatalf("name %q accepted", name)
		}
	}
}

func TestUnknownTargetIsNotSilentlyAccepted(t *testing.T) {
	if Targets["rulesync"] != true {
		t.Fatal("rulesync must be a known target")
	}
	if Targets["something-else"] {
		t.Fatal("unknown target must not be listed")
	}
}

// TestWriteRulesyncAcceptsASkillThatAlreadyNamesItsTargets covers the case the
// audit found: update_frontmatter reports "no change" as an error, so exporting a
// skill that already says targets: ["*"] used to fail instead of writing.
func TestWriteRulesyncAcceptsASkillThatAlreadyNamesItsTargets(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".rulesync")
	entry := sampleSkill(t, "demo-skill")
	body := strings.Replace(entry.Base, "description:", "targets: [\"*\"]\ndescription:", 1)
	entry.Base = body
	entry.Local = body
	written, err := WriteRulesync(dir, []skill.Skill{entry}, false)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	raw, err := os.ReadFile(written[0])
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if strings.Count(string(raw), "targets:") != 1 {
		t.Fatalf("targets key duplicated or lost:\n%s", raw)
	}
}

// TestWriteRulesyncRefusesACompanionThatEscapes keeps a fetched skill from
// writing outside its own directory, or replacing the rendered SKILL.md.
func TestWriteRulesyncRefusesACompanionThatEscapes(t *testing.T) {
	for _, rel := range []string{"../escape.md", "/etc/passwd", "SKILL.md", "references/../../escape.md"} {
		entry := sampleSkill(t, "demo-skill")
		entry.Assets = skill.AssetSet{rel: {Body: "x", Mode: 0o644}}
		if _, err := WriteRulesync(filepath.Join(t.TempDir(), ".rulesync"), []skill.Skill{entry}, false); err == nil {
			t.Fatalf("companion %q was accepted", rel)
		}
	}
}

// The exported tree is somebody else's input — rulesync, then whatever harness reads
// its output — so a skill the specification rejects must not be written there. This
// validates only the directory-safety of the name, so a skill `collider status` called
// `invalid` and `apply` refused to compile was exported happily: a broken skill
// delivered to a reader that cannot report back.
func TestWriteRulesyncRefusesASkillTheCompilerWouldRefuse(t *testing.T) {
	cases := map[string]skill.Skill{
		"non-conforming name": {
			Name: "Bad_Name",
			Base: "---\nname: Bad_Name\ndescription: d\n---\n## Rules\n- x\n",
		},
		"compatibility over 500": {
			Name: "long-compat",
			Base: "---\nname: long-compat\ndescription: d\ncompatibility: " + strings.Repeat("a", 501) + "\n---\n## Rules\n- x\n",
		},
		"no description": {
			Name: "no-desc",
			Base: "---\nname: no-desc\n---\n## Rules\n- x\n",
		},
	}
	for label, entry := range cases {
		t.Run(label, func(t *testing.T) {
			dir := t.TempDir()
			_, err := WriteRulesync(dir, []skill.Skill{entry}, false)
			if err == nil {
				t.Fatalf("export accepted a skill the compiler refuses: %+v", entry)
			}
			if !strings.Contains(err.Error(), "collider status") {
				t.Fatalf("the refusal should point at the command that lists them all: %v", err)
			}
			if entries, statErr := os.ReadDir(filepath.Join(dir, "skills")); statErr == nil && len(entries) > 0 {
				t.Fatalf("a refused export wrote %d skill(s)", len(entries))
			}
		})
	}
}
