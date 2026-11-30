package compile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

func policyTarget(t *testing.T, policy string) config.ResolvedTarget {
	t.Helper()
	dir := t.TempDir()
	target := config.ResolvedTarget{Scope: "global", Root: dir}
	target.Target = config.Target{Type: "claude_code", Path: dir, SymlinkPolicy: policy}
	return target
}

func linked(t *testing.T, dir, link string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(dir, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
}

// The default must stay the cautious one: an external symlink is somebody else's
// directory, and writing through it is how a compile silently edits another tool.
func TestSkipWithWarningLeavesAnExternalSymlinkAlone(t *testing.T) {
	target := policyTarget(t, "")
	outside := filepath.Join(t.TempDir(), "theirs")
	dir := filepath.Join(target.Path, "sysdbg")
	linked(t, outside, dir)

	plans, err := PlanWithin(skill.Skill{Name: "sysdbg", Description: "debug by evidence", Local: "---\nname: sysdbg\ndescription: debug by evidence\n---\n", HasLocal: true}, target, nil)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(plans) != 1 || plans[0].Action != ActionSkip {
		t.Fatalf("plans = %+v", plans)
	}
	if !strings.Contains(plans[0].Detail, "external symlink") || !strings.Contains(plans[0].Detail, "skip_with_warning") {
		t.Fatalf("detail = %q", plans[0].Detail)
	}
	if plans[0].DetachPath != "" {
		t.Fatalf("a skip must not name a link to remove: %q", plans[0].DetachPath)
	}
}

// follow_canonical is the "this link already is my source" case: the canonical copy
// is the file of record, so there is nothing to write.
func TestFollowCanonicalSkipsALinkThatPointsAtOurOwnCopy(t *testing.T) {
	target := policyTarget(t, "follow_canonical")
	home := t.TempDir()
	canonical := filepath.Join(home, "canonical", "global", "sysdbg")
	dir := filepath.Join(target.Path, "sysdbg")
	linked(t, canonical, dir)

	plans, err := PlanWithin(skill.Skill{Name: "sysdbg", Description: "debug by evidence", Local: "---\nname: sysdbg\ndescription: debug by evidence\n---\n", HasLocal: true}, target, nil)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(plans) != 1 || plans[0].Action != ActionSkip {
		t.Fatalf("plans = %+v", plans)
	}
	if !strings.Contains(plans[0].Detail, "symlink into canonical") {
		t.Fatalf("detail = %q", plans[0].Detail)
	}
}

// follow_canonical must not follow a link that leaves the canonical tree: the
// policy is about our own copies, not about trusting any symlink.
func TestFollowCanonicalStillRefusesAnOutsideLink(t *testing.T) {
	target := policyTarget(t, "follow_canonical")
	outside := filepath.Join(t.TempDir(), "theirs")
	dir := filepath.Join(target.Path, "sysdbg")
	linked(t, outside, dir)

	plans, err := PlanWithin(skill.Skill{Name: "sysdbg", Description: "debug by evidence", Local: "---\nname: sysdbg\ndescription: debug by evidence\n---\n", HasLocal: true}, target, nil)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(plans) != 1 || plans[0].Action != ActionSkip || !strings.Contains(plans[0].Detail, "external symlink") {
		t.Fatalf("plans = %+v", plans)
	}
}

// copy_detach is the one policy that writes: it replaces the link with a copy it
// owns, and it says which link to remove so the writer never writes through it.
func TestCopyDetachPlansTheLinkForRemoval(t *testing.T) {
	target := policyTarget(t, "copy_detach")
	outside := filepath.Join(t.TempDir(), "theirs")
	dir := filepath.Join(target.Path, "sysdbg")
	linked(t, outside, dir)

	plans, err := PlanWithin(skill.Skill{Name: "sysdbg", Description: "debug by evidence", Local: "---\nname: sysdbg\ndescription: debug by evidence\n---\n", HasLocal: true}, target, nil)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("plans = %+v", plans)
	}
	if plans[0].DetachPath != dir {
		t.Fatalf("DetachPath = %q, want %q", plans[0].DetachPath, dir)
	}
	if plans[0].Action != ActionCreate {
		t.Fatalf("action = %q, want create (a link is not a previous version)", plans[0].Action)
	}
	if !strings.Contains(plans[0].Detail, "copy_detach") {
		t.Fatalf("detail = %q", plans[0].Detail)
	}
}

// A dangling link cannot be resolved, so every policy falls back to the warning
// rather than writing to a path that does not exist.
func TestADanglingSymlinkIsNeverFollowed(t *testing.T) {
	target := policyTarget(t, "copy_detach")
	dir := filepath.Join(target.Path, "sysdbg")
	if err := os.MkdirAll(target.Path, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "gone"), dir); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	plans, err := PlanWithin(skill.Skill{Name: "sysdbg", Description: "debug by evidence", Local: "---\nname: sysdbg\ndescription: debug by evidence\n---\n", HasLocal: true}, target, nil)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(plans) != 1 || plans[0].Action != ActionSkip || plans[0].DetachPath != "" {
		t.Fatalf("plans = %+v", plans)
	}
}
