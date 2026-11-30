package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/collide"
)

// A report that splits a skill into a reference document writes both halves in
// one run, into the skill's own directory, and rollback takes both away. Halves
// that land under different stamps are the failure this pins.
func TestApplyWritesTheReferenceDocumentBesideTheSkill(t *testing.T) {
	home := setupHome(t)
	dest := writeSecondSkill(t, home, "sysdbg")
	base := canonicalBody("sysdbg")
	patched := strings.Replace(base, "- Reproduce the failure.", "- Reproduce the failure.\n- Read references/debugging.md before guessing.", 1)
	report := writeReport(t, home, collide.Accepted{
		Candidate: collide.Candidate{SkillName: "sysdbg", CollisionType: "missing_guardrail", Confidence: 0.9},
		Path:      dest,
		BaseHash:  hashText(base),
		Patched:   patched,
		Files:     map[string]string{"references/debugging.md": "# Debugging\n\n- read the error\n"},
	})

	if _, errOut, err := runCLI(t, "apply", "--report", report); err != nil {
		t.Fatalf("apply: %v\n%s", err, errOut)
	}

	ref := filepath.Join(filepath.Dir(dest), "references", "debugging.md")
	raw, err := os.ReadFile(ref)
	if err != nil {
		t.Fatalf("the reference document was not written: %v", err)
	}
	if !strings.Contains(string(raw), "read the error") {
		t.Fatalf("wrong bytes in the companion: %q", raw)
	}

	stamps := listBackupStamps(home)
	if len(stamps) != 1 {
		t.Fatalf("one apply must leave one stamp, got %v", stamps)
	}
	manifest, err := readManifest(home, stamps[0])
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	if _, ok := manifest.find("sysdbg", "canonical"); !ok {
		t.Fatal("the skill body is missing from the manifest")
	}

	if _, errOut, err := runCLI(t, "rollback", stamps[0]); err != nil {
		t.Fatalf("rollback: %v\n%s", err, errOut)
	}
	if _, err := os.Stat(ref); !os.IsNotExist(err) {
		t.Fatalf("rollback left the reference document behind (stat err = %v)", err)
	}
}

// create_file means create. A report that predates the file must not replace it,
// and the refusal has to be visible as a non-zero exit, not a silent overwrite.
func TestApplyRefusesToReplaceAnExistingReferenceDocument(t *testing.T) {
	home := setupHome(t)
	dest := writeSecondSkill(t, home, "sysdbg")
	ref := filepath.Join(filepath.Dir(dest), "references", "debugging.md")
	if err := os.MkdirAll(filepath.Dir(ref), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(ref, []byte("mine\n"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	base := canonicalBody("sysdbg")
	report := writeReport(t, home, collide.Accepted{
		Candidate: collide.Candidate{SkillName: "sysdbg", CollisionType: "missing_guardrail", Confidence: 0.9},
		Path:      dest,
		BaseHash:  hashText(base),
		Patched:   strings.Replace(base, "- Reproduce the failure.", "- Reproduce the failure.\n- extra", 1),
		Files:     map[string]string{"references/debugging.md": "# Debugging\n"},
	})

	_, errOut, err := runCLI(t, "apply", "--report", report)
	if err == nil {
		t.Fatalf("apply must refuse to replace an existing reference document\n%s", errOut)
	}
	raw, readErr := os.ReadFile(ref)
	if readErr != nil || string(raw) != "mine\n" {
		t.Fatalf("the existing file was overwritten: %q (%v)", raw, readErr)
	}
}
