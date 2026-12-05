package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// compiledHome initializes a home whose targets point into the temp dir, so no
// test ever writes to the user's real ~/.claude or ~/.agents.
func compiledHome(t *testing.T) string {
	return setupHome(t)
}

const adoptSkill = `---
name: my-debug
description: Debug by reading evidence before guessing
tags: [debugging]
---

# My Debug

## Core Rules

- Read the failing output verbatim before proposing a fix.

## Local Constraints

<!-- memory-collider:preserve:start -->

- Never run pnpm outside the repo root.

<!-- memory-collider:preserve:end -->
`

func writeAdoptSource(t *testing.T, home, content string) string {
	dir := filepath.Join(home, "sources", "my-debug")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(dir, "SKILL.md")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

func TestAdoptCompilesToEveryTargetAndRecordsBinding(t *testing.T) {
	home := compiledHome(t)
	source := writeAdoptSource(t, home, adoptSkill)

	if _, _, err := runCLI(t, "adopt", source); err != nil {
		t.Fatalf("adopt: %v", err)
	}

	canonical := filepath.Join(home, "canonical", "global", "my-debug", "SKILL.md")
	raw, err := os.ReadFile(canonical)
	if err != nil {
		t.Fatalf("canonical: %v", err)
	}
	if !strings.HasPrefix(string(raw), "---\nname: my-debug") {
		t.Fatalf("canonical lost its frontmatter: %s", raw)
	}
	if !strings.Contains(string(raw), "memory-collider:preserve:start") {
		t.Fatal("adopt must copy the preserve block verbatim")
	}

	for _, path := range []string{
		filepath.Join(home, "out", "claude", "skills", "my-debug", "SKILL.md"),
		filepath.Join(home, "out", "agents", "skills", "my-debug", "SKILL.md"),
		filepath.Join(home, "out", "cursor", "rules", "my-debug.mdc"),
		filepath.Join(home, "out", "AGENTS.md"),
	} {
		if _, err := os.ReadFile(path); err != nil {
			t.Fatalf("target not written %s: %v", path, err)
		}
	}

	agents, err := os.ReadFile(filepath.Join(home, "out", "AGENTS.md"))
	if err != nil {
		t.Fatalf("agents.md: %v", err)
	}
	if !strings.Contains(string(agents), `<!-- memory-collider:begin id="my-debug" hash="`) {
		t.Fatalf("fence missing its hash:\n%s", agents)
	}

	table, err := bindingTable(home)
	if err != nil {
		t.Fatalf("bindings: %v", err)
	}
	row := table.Find("my-debug", "global")
	if row == nil || len(row.Sources) != 1 || row.Sources[0] != source {
		t.Fatalf("binding not recorded: %+v", table.Bindings)
	}

	stamps := listBackupStamps(home)
	if len(stamps) != 1 {
		t.Fatalf("expected one manifest stamp, got %v", stamps)
	}
	manifestRaw, err := os.ReadFile(filepath.Join(home, "history", stamps[0], "manifest.json"))
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	var manifest installManifest
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		t.Fatalf("manifest json: %v", err)
	}
	targets := map[string]bool{}
	for _, row := range manifest.Files {
		targets[row.Target] = true
	}
	for _, want := range []string{"canonical", "claude_code", "agents_standard", "agents_md", "cursor"} {
		if !targets[want] {
			t.Fatalf("manifest is missing the %q row: %+v", want, manifest.Files)
		}
	}
}

func TestAdoptCarriesCompanionFiles(t *testing.T) {
	home := compiledHome(t)
	source := writeAdoptSource(t, home, adoptSkill)
	references := filepath.Join(filepath.Dir(source), "references", "checklist.md")
	if err := os.MkdirAll(filepath.Dir(references), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(references, []byte("# Checklist\n\n1. rehearse\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	if _, _, err := runCLI(t, "adopt", source); err != nil {
		t.Fatalf("adopt: %v", err)
	}

	for _, dir := range []string{
		filepath.Join(home, "canonical", "global", "my-debug"),
		filepath.Join(home, "out", "claude", "skills", "my-debug"),
		filepath.Join(home, "out", "agents", "skills", "my-debug"),
	} {
		raw, err := os.ReadFile(filepath.Join(dir, "references", "checklist.md"))
		if err != nil {
			t.Fatalf("%s lost its companion file: %v", dir, err)
		}
		if !strings.Contains(string(raw), "rehearse") {
			t.Fatalf("%s holds the wrong companion content: %q", dir, raw)
		}
	}
}

func TestAdoptRefusesToClobberADifferentCanonicalCopy(t *testing.T) {
	home := compiledHome(t)
	source := writeAdoptSource(t, home, adoptSkill)
	if _, _, err := runCLI(t, "adopt", source); err != nil {
		t.Fatalf("first adopt: %v", err)
	}
	edited := adoptSkill + "- Added by hand.\n"
	if err := os.WriteFile(source, []byte(edited), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, _, err := runCLI(t, "adopt", source)
	if err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("a differing canonical copy must need --force, got %v", err)
	}
	if _, _, err := runCLI(t, "adopt", source, "--force"); err != nil {
		t.Fatalf("--force must go through: %v", err)
	}
}

func TestAdoptRejectsUnusableFrontmatter(t *testing.T) {
	home := compiledHome(t)
	source := writeAdoptSource(t, home, "---\nname: My_Debug\ndescription: bad name\n---\n\n# x\n")
	_, _, err := runCLI(t, "adopt", source)
	if err == nil || !strings.Contains(err.Error(), "lowercase letters, digits and hyphens") {
		t.Fatalf("a name the specification forbids must be refused with the rule, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(home, "canonical", "global")); statErr != nil && !os.IsNotExist(statErr) {
		t.Fatalf("refused adopt must not write anything: %v", statErr)
	}
}

func TestFencedBlockSurvivesHandEditsOutsideTheFence(t *testing.T) {
	home := compiledHome(t)
	source := writeAdoptSource(t, home, adoptSkill)
	if _, _, err := runCLI(t, "adopt", source); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	path := filepath.Join(home, "out", "AGENTS.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	handEdited := "# Top rules\n\n- Never force-push main.\n\n" + string(raw) + "\n- Trailing rule.\n"
	if err := os.WriteFile(path, []byte(handEdited), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	updated := adoptSkill + "- Reproduce twice before editing.\n"
	if err := os.WriteFile(source, []byte(updated), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, _, err := runCLI(t, "adopt", source, "--force"); err != nil {
		t.Fatalf("second adopt: %v", err)
	}

	final, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reread: %v", err)
	}
	text := string(final)
	if !strings.HasPrefix(text, "# Top rules\n\n- Never force-push main.\n\n") || !strings.HasSuffix(text, "\n- Trailing rule.\n") {
		t.Fatalf("hand edits outside the fence were lost:\n%s", text)
	}
	if !strings.Contains(text, "Reproduce twice") {
		t.Fatalf("fence body was not refreshed:\n%s", text)
	}
	if strings.Count(text, "memory-collider:begin") != 1 {
		t.Fatalf("fence duplicated:\n%s", text)
	}
}

func TestSymlinkedTargetIsReportedNotOverwritten(t *testing.T) {
	home := compiledHome(t)
	source := writeAdoptSource(t, home, adoptSkill)
	external := filepath.Join(home, "external-cache")
	if err := os.MkdirAll(external, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(home, "out", "agents", "skills"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(external, filepath.Join(home, "out", "agents", "skills", "my-debug")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if _, _, err := runCLI(t, "adopt", source); err != nil {
		t.Fatalf("adopt must not fail because of one symlinked target: %v", err)
	}
	entries, err := os.ReadDir(external)
	if err != nil {
		t.Fatalf("external: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("an external package cache must never be written: %v", entries)
	}
}

func TestRollbackStampRestoresEveryTargetAndRemovesCreated(t *testing.T) {
	home := compiledHome(t)
	source := writeAdoptSource(t, home, adoptSkill)
	if _, _, err := runCLI(t, "adopt", source); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	created := listBackupStamps(home)
	if len(created) != 1 {
		t.Fatalf("stamps: %v", created)
	}

	updated := adoptSkill + "- Reproduce twice before editing.\n"
	if err := os.WriteFile(source, []byte(updated), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, _, err := runCLI(t, "adopt", source, "--force"); err != nil {
		t.Fatalf("second adopt: %v", err)
	}
	agents := filepath.Join(home, "out", "AGENTS.md")
	if raw, err := os.ReadFile(agents); err != nil || !strings.Contains(string(raw), "Reproduce twice") {
		t.Fatalf("second adopt did not update the fence: %v %s", err, raw)
	}

	stamps := listBackupStamps(home)
	if len(stamps) != 2 {
		t.Fatalf("expected a create stamp and an update stamp, got %v", stamps)
	}
	if _, _, err := runCLI(t, "rollback", stamps[1]); err != nil {
		t.Fatalf("rollback update stamp: %v", err)
	}
	if raw, err := os.ReadFile(agents); err != nil || strings.Contains(string(raw), "Reproduce twice") {
		t.Fatalf("rollback did not restore the fence: %v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(home, "out", "claude", "skills", "my-debug", "SKILL.md")); err != nil || strings.Contains(string(raw), "Reproduce twice") {
		t.Fatalf("rollback did not restore the target SKILL.md: %v", err)
	}

	if _, _, err := runCLI(t, "rollback", created[0]); err != nil {
		t.Fatalf("rollback create stamp: %v", err)
	}
	if _, err := os.Stat(agents); !os.IsNotExist(err) {
		t.Fatalf("a stamp that created AGENTS.md must delete it, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "out", "cursor", "rules", "my-debug.mdc")); !os.IsNotExist(err) {
		t.Fatalf("the created .mdc must be removed, got %v", err)
	}
}

// The compiler validates what it is handed, and `adopt` builds that struct by hand
// from parsed frontmatter. The first cut of the compatibility bound put the field on
// Skill and left this constructor alone, so adopt compiled a 501-character note the
// catalog loader would have refused — the bound was enforced on one path and not the
// other. This test drives the adopt path itself.
func TestAdoptRefusesASkillTheSpecificationWouldReject(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{
			name:    "compatibility over 500",
			body:    "---\nname: long-compat\ndescription: d\ncompatibility: " + strings.Repeat("a", 501) + "\n---\n## Rules\n- x\n",
			wantErr: "over the 500 limit",
		},
		{
			name:    "metadata with a non-string value",
			body:    "---\nname: bad-meta\ndescription: d\nmetadata:\n  tier: 3\n---\n## Rules\n- x\n",
			wantErr: "metadata.tier",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := setupHome(t)
			source := filepath.Join(home, "staging", "SKILL.md")
			if err := os.MkdirAll(filepath.Dir(source), 0o700); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			if err := os.WriteFile(source, []byte(tc.body), 0o600); err != nil {
				t.Fatalf("write source: %v", err)
			}
			_, _, err := runCLI(t, "adopt", source)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("adopt must refuse with %q, got %v", tc.wantErr, err)
			}
			for _, dir := range []string{filepath.Join(home, "canonical", "global"), filepath.Join(home, "out")} {
				if entries, statErr := os.ReadDir(dir); statErr == nil && len(entries) > 0 {
					t.Fatalf("a refused adopt wrote into %s", dir)
				}
			}
		})
	}
}
