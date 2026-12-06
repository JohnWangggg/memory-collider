package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/johnwangggg/memory-collider/internal/collide"
)

// writeSecondSkill seeds a second canonical skill so one run has to write two
// skills into the same shared targets.
// canonicalBody is the file a seeded skill holds, so a report can name its exact
// bytes without re-reading after the home is written.
func canonicalBody(name string) string {
	body := strings.Replace(localSkill, "systematic-debugging", name, -1)
	return strings.Replace(body, "Debug by evidence", "Second skill for the shared file", 1)
}

func writeSecondSkill(t *testing.T, home, name string) string {
	t.Helper()
	body := canonicalBody(name)
	dest := filepath.Join(home, "canonical", "global", name, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(dest, []byte(body), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	return dest
}

// TestApplyAndRollbackShareOneStamp is the reason the transaction exists: before
// it, the canonical backup and the compiled targets landed under two different
// stamps, so `collider rollback <stamp>` restored one half and left the patched
// canonical file (the half that matters) in place.
func TestApplyAndRollbackShareOneStamp(t *testing.T) {
	home := setupHome(t)
	dest := writeSecondSkill(t, home, "systematic-debugging")
	base := canonicalBody("systematic-debugging")
	patched := strings.Replace(base, "- Reproduce the failure.", "- Reproduce the failure.\n- One stamp for both halves.", 1)
	report := writeReport(t, home, collide.Accepted{
		Candidate: collide.Candidate{SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.9},
		Path:      dest,
		BaseHash:  hashText(base),
		Patched:   patched,
	})

	if _, errOut, err := runCLI(t, "apply", "--report", report); err != nil {
		t.Fatalf("apply: %v\n%s", err, errOut)
	}

	stamps := listBackupStamps(home)
	if len(stamps) != 1 {
		t.Fatalf("one apply must leave one stamp, got %v", stamps)
	}
	manifest, err := readManifest(home, stamps[0])
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	targets := map[string]bool{}
	for _, row := range manifest.Files {
		targets[row.Target] = true
	}
	for _, want := range []string{"canonical", "agents_md", "claude_code"} {
		if !targets[want] {
			t.Fatalf("manifest is missing the %q half of the run: %+v", want, manifest.Files)
		}
	}

	if _, errOut, err := runCLI(t, "rollback", stamps[0]); err != nil {
		t.Fatalf("rollback: %v\n%s", err, errOut)
	}
	canon, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read canonical: %v", err)
	}
	if strings.Contains(string(canon), "One stamp for both halves.") {
		t.Fatalf("rollback left the patch in canonical:\n%s", canon)
	}
	// The fenced block was in a file this run created, so rolling back deletes the
	// file rather than leaving an empty shell behind.
	if agents, err := os.ReadFile(filepath.Join(home, "out", "AGENTS.md")); err == nil && strings.Contains(string(agents), "One stamp for both halves.") {
		t.Fatalf("rollback left the patch in a target:\n%s", agents)
	}
}

// TestTwoSkillsKeepBothBlocksInOneSharedFile pins the overlay: each skill's
// fenced block is computed against what this run already staged, so the second
// skill sees the first one's block and appends beside it instead of replacing it.
func TestTwoSkillsKeepBothBlocksInOneSharedFile(t *testing.T) {
	home := setupHome(t)
	first := writeSecondSkill(t, home, "systematic-debugging")
	second := writeSecondSkill(t, home, "release-checklist")
	firstBase := canonicalBody("systematic-debugging")
	firstPatched := strings.Replace(firstBase, "- Reproduce the failure.", "- Reproduce the failure.\n- rule-from-first.", 1)
	secondBase := canonicalBody("release-checklist")
	secondPatched := strings.Replace(secondBase, "- Reproduce the failure.", "- Reproduce the failure.\n- rule-from-second.", 1)

	report := writeReport(t, home,
		collide.Accepted{
			Candidate: collide.Candidate{SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.9},
			Path:      first, BaseHash: hashText(firstBase), Patched: firstPatched,
		},
		collide.Accepted{
			Candidate: collide.Candidate{SkillName: "release-checklist", CollisionType: "missing_guardrail", Confidence: 0.9},
			Path:      second, BaseHash: hashText(secondBase), Patched: secondPatched,
		},
	)
	if _, errOut, err := runCLI(t, "apply", "--report", report); err != nil {
		t.Fatalf("apply: %v\n%s", err, errOut)
	}

	raw, err := os.ReadFile(filepath.Join(home, "out", "AGENTS.md"))
	if err != nil {
		t.Fatalf("read AGENTS.md: %v", err)
	}
	for _, want := range []string{`id="systematic-debugging"`, `id="release-checklist"`, "rule-from-first", "rule-from-second"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("AGENTS.md lost %q:\n%s", want, raw)
		}
	}
}

// TestDryRunPreviewsEveryFileAndWritesNone proves the dry run is a preview of the
// whole plan, not just of the canonical file: it must name the target files it
// would write and leave history and the filesystem untouched.
func TestDryRunPreviewsEveryFileAndWritesNone(t *testing.T) {
	home := setupHome(t)
	dest := writeSecondSkill(t, home, "systematic-debugging")
	base := canonicalBody("systematic-debugging")
	patched := strings.Replace(base, "- Reproduce the failure.", "- Reproduce the failure.\n- dry-run-only.", 1)
	report := writeReport(t, home, collide.Accepted{
		Candidate: collide.Candidate{SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.9},
		Path:      dest, BaseHash: hashText(base), Patched: patched,
	})

	out, errOut, err := runCLI(t, "apply", "--report", report, "--dry-run")
	if err != nil {
		t.Fatalf("dry run: %v\n%s\n%s", err, errOut, out)
	}
	if !strings.Contains(out, "would") {
		t.Fatalf("a dry run must say what it would do:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		// The trailer says "nothing written"; a per-file line saying "written"
		// would be the claim that matters.
		if strings.HasPrefix(strings.TrimSpace(line), "written") {
			t.Fatalf("a dry run reported a write:\n%s", out)
		}
	}
	// dest is the fixture's own input, so it must be untouched rather than absent.
	if got, err := os.ReadFile(dest); err != nil || string(got) != base {
		t.Fatalf("dry run rewrote %s (err %v):\n%s", dest, err, got)
	}
	for _, path := range []string{
		filepath.Join(home, "out", "AGENTS.md"),
		filepath.Join(home, "out", "claude", "skills", "systematic-debugging", "SKILL.md"),
	} {
		if _, err := os.Stat(path); err == nil {
			t.Fatalf("dry run wrote %s", path)
		}
	}
	if stamps := listBackupStamps(home); len(stamps) != 0 {
		t.Fatalf("dry run allocated history stamps: %v", stamps)
	}
}

// TestApplyRefusesToRunAlongsideAnotherRun covers the lock: a second apply must
// say who owns the home rather than interleave its writes with the first one.
func TestApplyRefusesToRunAlongsideAnotherRun(t *testing.T) {
	// The production wait is two minutes; a test that waited it out would stall the
	// package for the rest of the suite's lifetime.
	original := lockWait
	lockWait = 50 * time.Millisecond
	t.Cleanup(func() { lockWait = original })

	home := setupHome(t)
	dest := writeSecondSkill(t, home, "systematic-debugging")
	report := writeReport(t, home, collide.Accepted{
		Candidate: collide.Candidate{SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.9},
		Path:      dest, BaseHash: hashText(canonicalBody("systematic-debugging")),
		Patched: strings.Replace(canonicalBody("systematic-debugging"), "- Reproduce the failure.", "- Reproduce the failure.\n- locked.", 1),
	})

	lockPath := filepath.Join(home, "state", "run.lock")
	// The holder is this very process: alive by definition, so the lock cannot be
	// mistaken for debris left by a crash.
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(lockPath, []byte(strconv.Itoa(os.Getpid())+" 2026-11-27T00:00:00Z\n"), 0o600); err != nil {
		t.Fatalf("write lock: %v", err)
	}

	out, errOut, err := runCLI(t, "apply", "--report", report)
	if err == nil {
		t.Fatalf("apply must refuse while another run holds the lock:\n%s%s", out, errOut)
	}
	if !strings.Contains(err.Error(), "another collider run owns") {
		t.Fatalf("unexpected error: %v", err)
	}
	if raw, readErr := os.ReadFile(dest); readErr != nil || strings.Contains(string(raw), "- locked.") {
		t.Fatalf("a refused run wrote the skill: %v\n%s", readErr, raw)
	}
}

// TestSecondApplyRefusesToOverwriteAHandEditedTarget covers the other half of the
// ownership lock: a target collider wrote, then someone edited, must not be rebuilt over.
func TestSecondApplyRefusesToOverwriteAHandEditedTarget(t *testing.T) {
	home := setupHome(t)
	dest := writeSecondSkill(t, home, "systematic-debugging")
	base := canonicalBody("systematic-debugging")
	patched := strings.Replace(base, "- Reproduce the failure.", "- Reproduce the failure.\n- first-run.", 1)
	report := writeReport(t, home, collide.Accepted{
		Candidate: collide.Candidate{SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.9},
		Path:      dest, BaseHash: hashText(base), Patched: patched,
	})
	if _, errOut, err := runCLI(t, "apply", "--report", report); err != nil {
		t.Fatalf("first apply: %v\n%s", err, errOut)
	}

	target := filepath.Join(home, "out", "claude", "skills", "systematic-debugging", "SKILL.md")
	handEdited := string(mustRead(t, target)) + "\n- added by hand after the apply.\n"
	if err := os.WriteFile(target, []byte(handEdited), 0o644); err != nil {
		t.Fatalf("hand edit: %v", err)
	}

	canonical := string(mustRead(t, dest))
	second := strings.Replace(canonical, "- first-run.", "- second-run.", 1)
	report2 := writeReport(t, home, collide.Accepted{
		Candidate: collide.Candidate{SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.9},
		Path:      dest, BaseHash: hashText(canonical), Patched: second,
	})
	out, errOut, err := runCLI(t, "apply", "--report", report2)
	if err == nil && !strings.Contains(out, "edited by hand") {
		t.Fatalf("the run must report the hand edit:\n%s%s", out, errOut)
	}
	raw := string(mustRead(t, target))
	if !strings.Contains(raw, "added by hand after the apply.") {
		t.Fatalf("the hand edit was overwritten:\n%s", raw)
	}
	if strings.Contains(raw, "second-run.") {
		t.Fatalf("the refused target was written anyway:\n%s", raw)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return raw
}

// The full chain the audit asks for, in one test: two skills land in one
// transaction, a hand edit makes the next apply refuse that target, and a single
// rollback stamp undoes everything the first run wrote — including the shared
// AGENTS.md both skills contributed to.
func TestTheWholeChainKeepsOneStampAndRefusesAHandEditedTarget(t *testing.T) {
	home := setupHome(t)
	dest := writeSecondSkill(t, home, "sysdbg")
	base := canonicalBody("sysdbg")
	deployDest := writeSecondSkill(t, home, "deploy")
	deployBase := canonicalBody("deploy")

	report := writeReport(t, home,
		collide.Accepted{
			Candidate: collide.Candidate{SkillName: "sysdbg", CollisionType: "missing_guardrail", Confidence: 0.9},
			Path:      dest,
			BaseHash:  hashText(base),
			Patched:   strings.Replace(base, "- Reproduce the failure.", "- Reproduce the failure.\n- Read the error first.", 1),
		},
		collide.Accepted{
			Candidate: collide.Candidate{SkillName: "deploy", CollisionType: "missing_guardrail", Confidence: 0.8},
			Path:      deployDest,
			BaseHash:  hashText(deployBase),
			Patched:   strings.Replace(deployBase, "- Reproduce the failure.", "- Reproduce the failure.\n- Check the release notes.", 1),
		},
	)
	if _, errOut, err := runCLI(t, "apply", "--report", report); err != nil {
		t.Fatalf("first apply: %v\n%s", err, errOut)
	}

	stamps := listBackupStamps(home)
	if len(stamps) != 1 {
		t.Fatalf("two skills, one run, one stamp; got %v", stamps)
	}
	manifest, err := readManifest(home, stamps[0])
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	targets := map[string]bool{}
	for _, file := range manifest.Files {
		targets[file.Target] = true
	}
	for _, want := range []string{"canonical", "claude_code", "agents_standard", "agents_md", "cursor"} {
		if !targets[want] {
			t.Fatalf("manifest is missing %s: %+v", want, manifest.Files)
		}
	}

	// A hand edit to one compiled target: the next run must refuse that target
	// and say why, instead of writing over the user's change.
	shared := filepath.Join(home, "out", "AGENTS.md")
	if _, err := os.Stat(shared); err != nil {
		t.Fatalf("the shared file was not written: %v", err)
	}
	raw, err := os.ReadFile(shared)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if err := os.WriteFile(shared, append(raw, []byte("\n- a line the user added by hand\n")...), 0o600); err != nil {
		t.Fatalf("hand edit: %v", err)
	}

	if _, errOut, err := runCLI(t, "apply", "--report", report); err == nil {
		t.Fatalf("the second apply must not report success over a hand-edited file\n%s", errOut)
	}

	rollbackOut, rollbackErr, err := runCLI(t, "rollback", stamps[0])
	// A rollback that leaves a hand-edited file behind is not a success: the exit
	// code is what a script reads, and "part of the stamp is still on disk" must not
	// look like "rolled back".
	var rollbackCoded *exitError
	if !errors.As(err, &rollbackCoded) || rollbackCoded.code != 2 {
		t.Fatalf("a rollback that preserved a hand edit must exit 2, got %v\n%s%s", err, rollbackOut, rollbackErr)
	}
	// The hand-edited shared file is the one thing rollback must not touch: it
	// holds the user's line, so the run says so and leaves it alone.
	kept, err := os.ReadFile(shared)
	if err != nil {
		t.Fatalf("rollback deleted a hand-edited file: %v", err)
	}
	if !strings.Contains(string(kept), "a line the user added by hand") {
		t.Fatalf("rollback rewrote a hand-edited file:\n%s", kept)
	}
	if !strings.Contains(rollbackOut, "edited after the apply") {
		t.Fatalf("rollback did not explain the skip:\n%s", rollbackOut)
	}
	// The canonical copy existed before the run, so rollback restores its bytes
	// instead of deleting it: an update undoes to the previous version.
	restored, err := os.ReadFile(filepath.Join(home, "canonical", "global", "sysdbg", "SKILL.md"))
	if err != nil {
		t.Fatalf("read canonical: %v", err)
	}
	if string(restored) != base {
		t.Fatalf("rollback did not restore the canonical body:\n%s", restored)
	}
}

// A partial rollback used to exit 0. The skipped files are preserved on purpose —
// they hold hand edits — but a script reads the exit code, not the sentence above it,
// and "part of the stamp is still on disk" is exactly what it must not read as done.
// The apply path already refuses partial success for the same reason.
func TestAPartialRollbackIsNotASuccess(t *testing.T) {
	home := setupHome(t)
	external := filepath.Join(home, "outside")
	entry := writeSecondSkill(t, home, "systematic-debugging")
	if err := os.MkdirAll(external, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	_ = entry

	base := canonicalBody("systematic-debugging")
	patched := strings.Replace(base, "- Reproduce the failure.", "- Reproduce the failure.\n- Partial rollback.", 1)
	report := writeReport(t, home, collide.Accepted{
		Candidate: collide.Candidate{SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.9},
		Path:      filepath.Join(home, "canonical", "global", "systematic-debugging", "SKILL.md"),
		BaseHash:  hashText(base),
		Patched:   patched,
	})
	if _, errOut, err := runCLI(t, "apply", "--report", report); err != nil {
		t.Fatalf("apply: %v\n%s", err, errOut)
	}

	// Hand-edit one compiled target: rolling back must preserve it, and must say so
	// through the exit code.
	target := filepath.Join(home, "out", "claude", "skills", "systematic-debugging", "SKILL.md")
	if err := os.WriteFile(target, []byte("hand edited\n"), 0o600); err != nil {
		t.Fatalf("hand edit: %v", err)
	}
	stamps := listBackupStamps(home)
	if len(stamps) != 1 {
		t.Fatalf("stamps = %v", stamps)
	}
	out, _, rollbackErr := runCLI(t, "rollback", stamps[0])
	var coded *exitError
	if !errors.As(rollbackErr, &coded) || coded.code != 2 {
		t.Fatalf("a partial rollback must exit 2, got %v\n%s", rollbackErr, out)
	}
	raw, readErr := os.ReadFile(target)
	if readErr != nil || string(raw) != "hand edited\n" {
		t.Fatalf("the hand edit must be preserved: %v %q", readErr, raw)
	}
}

// A complete rollback stays a success: the non-zero code above is about files left
// behind, not about refusing to roll back.
func TestACompleteRollbackStillExitsZero(t *testing.T) {
	home := setupHome(t)
	writeSecondSkill(t, home, "systematic-debugging")
	base := canonicalBody("systematic-debugging")
	patched := strings.Replace(base, "- Reproduce the failure.", "- Reproduce the failure.\n- Complete rollback.", 1)
	report := writeReport(t, home, collide.Accepted{
		Candidate: collide.Candidate{SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.9},
		Path:      filepath.Join(home, "canonical", "global", "systematic-debugging", "SKILL.md"),
		BaseHash:  hashText(base),
		Patched:   patched,
	})
	if _, errOut, err := runCLI(t, "apply", "--report", report); err != nil {
		t.Fatalf("apply: %v\n%s", err, errOut)
	}
	stamps := listBackupStamps(home)
	if _, errOut, err := runCLI(t, "rollback", stamps[0]); err != nil {
		t.Fatalf("a clean rollback must succeed: %v\n%s", err, errOut)
	}
}

// A value shaped like a stamp but with no manifest behind it is a mistyped or expired
// stamp, not a skill name. Falling through searched the backup list for a skill called
// "20260101T000000Z" and answered "no backup for skill …", pointing the reader at the
// wrong half of the command.
func TestRollbackDistinguishesAMissingStampFromAMissingSkillBackup(t *testing.T) {
	setupHome(t)

	_, errOut, err := runCLI(t, "rollback", "20260101T000000Z")
	var coded *exitError
	if !errors.As(err, &coded) || coded.code != 2 {
		t.Fatalf("exit = %v, want 2", err)
	}
	if !strings.Contains(err.Error(), "no rollback point") || strings.Contains(err.Error(), "no backup for skill") {
		t.Fatalf("a missing stamp must be named as a stamp: %v", err)
	}
	if !strings.Contains(err.Error(), "collider history") {
		t.Fatalf("the refusal should say where the stamps are listed: %v", err)
	}
	_ = errOut

	// A real skill name keeps the older answer, because that is a different mistake.
	if _, _, err := runCLI(t, "rollback", "no-such-skill"); err == nil || !strings.Contains(err.Error(), "no backup for skill") {
		t.Fatalf("a skill without backups must still say so, got %v", err)
	}
}
