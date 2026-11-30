package upstream

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeOKFPack lays out a knowledge pack the way 需求 6.1 item 4 describes:
// an index at the root, procedural notes, one drafted note, one deprecated note,
// a prose note, a note with a one-hop reference, and a link that escapes the pack.
func writeOKFPack(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "index.md"), "# Knowledge Pack\n\nSee [the rules](rules/db.md).\n")
	writeFile(t, filepath.Join(root, "rules", "db.md"), `---
name: database-migration-safety
type: guardrail
status: published
description: Never change a schema in place.
tags: [db, migration]
---
# Database Migration Safety

Before editing a migration, rehearse it against a copy.

See [the pprof guide](../references/pprof.md) and [the vendor docs](https://example.com/x).
`)
	writeFile(t, filepath.Join(root, "references", "pprof.md"), "# pprof Guide\n\nRead the profile before guessing.\n")
	writeFile(t, filepath.Join(root, "rules", "wip.md"), `---
type: rule
status: draft
---
# Work in progress
`)
	writeFile(t, filepath.Join(root, "rules", "old.md"), `---
type: procedure
status: deprecated
---
# Old way
`)
	writeFile(t, filepath.Join(root, "notes", "opinion.md"), `---
type: note
---
# My opinion

Just prose.
`)
	writeFile(t, filepath.Join(root, "rules", "escape.md"), "---\ntype: rule\n---\n\n[outside](../../etc/passwd)\n")
	return root
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func TestLoadOKFKeepsOnlyProceduralPublishedNotes(t *testing.T) {
	root := writeOKFPack(t)
	skills, notes, err := LoadOKF(root, nil)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(notes) != 0 {
		t.Fatalf("unexpected notes: %v", notes)
	}
	var names []string
	for _, skill := range skills {
		names = append(names, skill.Name)
	}
	joined := strings.Join(names, ",")
	if !strings.Contains(joined, "database-migration-safety") {
		t.Fatalf("published guardrail dropped: %v", names)
	}
	// The escape note is procedural and published, so it is a skill; the draft,
	// the deprecated note and the prose note are not.
	if len(skills) != 2 {
		t.Fatalf("skills = %v, want the guardrail and the escape rule", names)
	}
	for _, skill := range skills {
		if strings.Contains(skill.Name, "wip") || strings.Contains(skill.Name, "old") || strings.Contains(skill.Name, "opinion") {
			t.Fatalf("non-procedural note became a skill: %q", skill.Name)
		}
	}
}

func TestLoadOKFAttachesTheOneHopReference(t *testing.T) {
	root := writeOKFPack(t)
	skills, _, err := LoadOKF(root, []string{"rules"})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	var guardrail *Skill
	for index := range skills {
		if skills[index].Name == "database-migration-safety" {
			guardrail = &skills[index]
		}
	}
	if guardrail == nil {
		t.Fatalf("guardrail missing: %+v", skills)
	}
	body, ok := guardrail.Content["SKILL.md"]
	if !ok {
		t.Fatalf("no SKILL.md in the snapshot: %v", guardrail.Content)
	}
	if !strings.HasPrefix(body, "---\nname: database-migration-safety\n") {
		t.Fatalf("snapshot lost its frontmatter: %q", body[:40])
	}
	if !strings.Contains(body, "rehearse it against a copy") {
		t.Fatalf("snapshot lost the procedure body: %q", body)
	}
	reference, ok := guardrail.Content["references/pprof.md"]
	if !ok {
		t.Fatalf("one-hop reference not attached: %v", keysOf(guardrail.Content))
	}
	if !strings.Contains(reference, "Read the profile") {
		t.Fatalf("reference body wrong: %q", reference)
	}
	for key := range guardrail.Content {
		if strings.Contains(key, "etc/passwd") {
			t.Fatalf("a link escaping the pack was followed: %v", keysOf(guardrail.Content))
		}
	}
}

func TestLoadOKFRejectsSomethingThatIsNotAPack(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "rules", "db.md"), "---\ntype: rule\n---\n# x\n")
	if _, _, err := LoadOKF(root, nil); err == nil {
		t.Fatal("a directory with no index.md / okf.yaml must be refused")
	}
	if _, _, err := LoadOKF(filepath.Join(root, "absent"), nil); err == nil {
		t.Fatal("a missing path must be refused")
	}
}

func TestLoadOKFNamesUnnamedNotesFromTheirPath(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "okf.yaml"), "version: 0.2\n")
	writeFile(t, filepath.Join(root, "guardrails", "Deploy.md"), "---\ntype: guardrail\n---\n# Deploy\n\nDo not deploy on Friday.\n")
	skills, _, err := LoadOKF(root, nil)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(skills) != 1 || skills[0].Name != "guardrails-deploy" {
		t.Fatalf("derived name = %+v", skills)
	}
}

func keysOf(assets map[string]string) []string {
	keys := make([]string, 0, len(assets))
	for key := range assets {
		keys = append(keys, key)
	}
	return keys
}

func TestLoadOKFSkipsSymlinkedReferences(t *testing.T) {
	// A link inside the pack is a path, not a permission: a symlink in the pack
	// can point at ~/.ssh/id_rsa, and following it hands the whole host to any
	// upstream author. The reference must be skipped, not read.
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "index.md"), "# Pack\n")
	outside := t.TempDir()
	secret := filepath.Join(outside, "id_rsa")
	writeFile(t, secret, "PRIVATE KEY MATERIAL\n")
	writeFile(t, filepath.Join(root, "rules", "guard.md"), `---
name: guard
type: guardrail
status: published
description: Guards something.
---
# Guard

See [the keys](../references/keys.md).
`)
	if err := os.MkdirAll(filepath.Join(root, "references"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "references", "keys.md")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	skills, notes, err := LoadOKF(root, []string{"rules"})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(notes) != 0 || len(skills) != 1 {
		t.Fatalf("skills = %+v, notes = %v", skills, notes)
	}
	for key, body := range skills[0].Content {
		if strings.Contains(body, "PRIVATE KEY MATERIAL") {
			t.Fatalf("host file content leaked into %q", key)
		}
	}
	if _, ok := skills[0].Content["references/keys.md"]; ok {
		t.Fatalf("symlinked reference attached: %v", keysOf(skills[0].Content))
	}
}

func TestLoadOKFEscapesGeneratedFrontmatter(t *testing.T) {
	// The generated SKILL.md is what the scanner and the harness parse, so the
	// note's own name, description and tags must survive a round trip through
	// YAML — and an attachment may never take the SKILL.md name.
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "index.md"), "# Pack\n")
	writeFile(t, filepath.Join(root, "SKILL.md"), "ROOT PACK README, not a skill\n")
	writeFile(t, filepath.Join(root, "rules", "tricky.md"), `---
name: "deps: pinned"
type: guardrail
status: published
description: "Uses: colons, [brackets] and #hash"
tags: ["a: b", "c"]
---
# Tricky

See [the pack root](../SKILL.md).
`)

	skills, notes, err := LoadOKF(root, []string{"rules"})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(notes) != 0 || len(skills) != 1 {
		t.Fatalf("skills = %+v, notes = %v", skills, notes)
	}
	markdown := skills[0].Content[SkillFileName]
	if strings.Contains(markdown, "ROOT PACK README") {
		t.Fatalf("an attachment overwrote the generated SKILL.md: %q", markdown)
	}
	var parsed okfNote
	if err := decodeFrontmatter(markdown, &parsed); err != nil {
		t.Fatalf("generated frontmatter does not parse: %v\n%s", err, markdown)
	}
	if parsed.Name != "deps: pinned" || parsed.Description != "Uses: colons, [brackets] and #hash" {
		t.Fatalf("frontmatter round trip = %+v", parsed)
	}
	if len(parsed.Tags) != 2 || parsed.Tags[0] != "a: b" || parsed.Tags[1] != "c" {
		t.Fatalf("tags round trip = %v", parsed.Tags)
	}
	if strings.Contains(markdown, "[asset: SKILL.md]") {
		t.Fatalf("a dropped attachment still left an asset marker: %q", markdown)
	}
}
