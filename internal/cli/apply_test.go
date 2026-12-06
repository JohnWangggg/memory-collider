package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/collide"

	"github.com/johnwangggg/memory-collider/internal/testutil"
)

// setupHome initializes a home whose every target points into the temp dir. Tests
// must never point a target at $HOME: `collider init` also installs the trigger skill into
// the first configured claude_code target, so the shipped defaults would seed the
// developer's real ~/.claude/skills.
func setupHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("MEMORY_COLLIDER_HOME", home)
	t.Setenv("MEMORY_COLLIDER_REMOTE_KEY", "test-key")
	if _, errOut, err := runCLI(t, "init"); err != nil {
		t.Fatalf("init: %v\n%s", err, errOut)
	}
	redirectTargets(t, home)
	return home
}

func jsonQuote(value string) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func writeReport(t *testing.T, home string, accepted ...collide.Accepted) string {
	t.Helper()
	dir := filepath.Join(home, "reports")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(dir, "collide-test.json")
	raw, err := json.Marshal(collide.Report{Version: "1", Accepted: accepted})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

func runCLI(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	root := NewRootCmd()
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errOut.String(), err
}

const localSkill = `---
name: systematic-debugging
description: Debug by evidence
---

# Systematic Debugging

## Core Rules

- Reproduce the failure.

## Local Constraints

<!-- memory-collider:preserve:start -->
- use uv
<!-- memory-collider:preserve:end -->
`

func TestApplyWritesCanonicalWithBackupAndLedger(t *testing.T) {
	home := setupHome(t)
	dest := filepath.Join(home, "canonical", "global", "systematic-debugging", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(dest, []byte(localSkill), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}

	patched := strings.Replace(localSkill, "- Reproduce the failure.", "- Reproduce the failure.\n- Read the error verbatim.", 1)
	path := writeReport(t, home, collide.Accepted{
		Candidate: collide.Candidate{SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.9},
		Path:      dest,
		BaseHash:  hashText(localSkill),
		Patched:   patched,
	})

	out, _, err := runCLI(t, "apply", "--report", path)
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	written, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(written), "Read the error verbatim") {
		t.Fatalf("patch not written:\n%s", written)
	}
	if !strings.Contains(string(written), "use uv") {
		t.Fatalf("preserve block lost:\n%s", written)
	}
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	testutil.ExpectMode(t, info, 0o600)

	backups, err := filepath.Glob(filepath.Join(home, "history", "*", "files", "*", "SKILL.md"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("expected one backup, got %v (%v)", backups, err)
	}
	if backup, _ := os.ReadFile(backups[0]); string(backup) != localSkill {
		t.Fatalf("backup is not the previous version:\n%s", backup)
	}

	ledger, err := os.ReadFile(filepath.Join(home, "state", "applied.jsonl"))
	if err != nil {
		t.Fatalf("ledger: %v", err)
	}
	if !strings.Contains(string(ledger), `"skill":"systematic-debugging"`) {
		t.Fatalf("ledger missing entry:\n%s", ledger)
	}
}

func TestApplyRefusesAfterDrift(t *testing.T) {
	home := setupHome(t)
	dest := filepath.Join(home, "canonical", "global", "systematic-debugging", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	edited := localSkill + "\n<!-- hand edit after the report was generated -->\n"
	if err := os.WriteFile(dest, []byte(edited), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	path := writeReport(t, home, collide.Accepted{
		Candidate: collide.Candidate{SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.9},
		Path:      dest,
		BaseHash:  hashText(localSkill),
		Patched:   localSkill + "\n- new rule\n",
	})

	out, errOut, err := runCLI(t, "apply", "--report", path)
	if err == nil {
		t.Fatalf("drift must fail:\n%s%s", out, errOut)
	}
	if !strings.Contains(err.Error(), "refused") {
		t.Fatalf("unexpected error: %v", err)
	}
	after, readErr := os.ReadFile(dest)
	if readErr != nil {
		t.Fatalf("read: %v", readErr)
	}
	if string(after) != edited {
		t.Fatalf("file was modified despite refusal:\n%s", after)
	}
}

func TestApplyCreatesCanonicalWhenSkillHasNoLocalCopy(t *testing.T) {
	home := setupHome(t)
	base := strings.Replace(localSkill, "systematic-debugging", "docker-hardening", 1)
	patched := strings.Replace(base, "- Reproduce the failure.", "- Reproduce the failure.\n- Never run as root.", 1)
	path := writeReport(t, home, collide.Accepted{
		Candidate: collide.Candidate{SkillName: "docker-hardening", CollisionType: "adopt_upstream", Confidence: 0.91},
		Path:      filepath.Join(home, "cache", "bases", "fixture", "docker-hardening", "SKILL.md"),
		BaseHash:  "",
		Patched:   patched,
	})

	if _, _, err := runCLI(t, "apply", "--report", path); err != nil {
		t.Fatalf("apply: %v", err)
	}
	dest := filepath.Join(home, "canonical", "global", "docker-hardening", "SKILL.md")
	written, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("canonical file not created: %v", err)
	}
	if !strings.Contains(string(written), "Never run as root") {
		t.Fatalf("patch missing:\n%s", written)
	}
	if cache, _ := os.ReadFile(filepath.Join(home, "cache", "bases", "fixture", "docker-hardening", "SKILL.md")); len(cache) != 0 {
		t.Fatal("apply must never write into the upstream cache")
	}
}

func TestApplyDryRunWritesNothing(t *testing.T) {
	home := setupHome(t)
	dest := filepath.Join(home, "canonical", "global", "systematic-debugging", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(dest, []byte(localSkill), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	path := writeReport(t, home, collide.Accepted{
		Candidate: collide.Candidate{SkillName: "systematic-debugging", CollisionType: "missing_guardrail", Confidence: 0.9},
		Path:      dest,
		BaseHash:  hashText(localSkill),
		Patched:   localSkill + "\n- dry run rule\n",
	})
	out, _, err := runCLI(t, "apply", "--report", path, "--dry-run")
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !strings.Contains(out, "dry run") {
		t.Fatalf("missing dry-run note:\n%s", out)
	}
	after, _ := os.ReadFile(dest)
	if string(after) != localSkill {
		t.Fatal("dry run modified the file")
	}
	if _, err := os.Stat(filepath.Join(home, "history")); err == nil {
		entries, _ := os.ReadDir(filepath.Join(home, "history"))
		if len(entries) > 0 {
			t.Fatalf("dry run created backups: %d", len(entries))
		}
	}
}

// redirectTargets rewrites every scope target into the temp home. `collider init` already
// ran (the trigger skill needs a claude_code target to land in), so the redirect has
// to happen before any command compiles or adopts.
func redirectTargets(t *testing.T, home string) {
	t.Helper()
	cfgPath := filepath.Join(home, "config.yaml")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	replaced := strings.Replace(string(raw), `      - type: claude_code
        path: ~/.claude/skills
        symlink_policy: skip_with_warning
      - type: agents_standard
        path: ~/.agents/skills
        symlink_policy: skip_with_warning`, `      - type: claude_code
        path: `+home+`/out/claude/skills
        symlink_policy: skip_with_warning
      - type: agents_standard
        path: `+home+`/out/agents/skills
        symlink_policy: skip_with_warning
      - type: agents_md
        path: `+home+`/out/AGENTS.md
        max_tokens: 300
      - type: cursor
        path: `+home+`/out/cursor/rules`, 1)
	if replaced == string(raw) {
		t.Fatal("could not redirect targets; the test would write to the real harness dirs")
	}
	replaced = disableMemTargets(t, replaced)
	if err := os.WriteFile(cfgPath, []byte(replaced), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

// disableMemTargets takes the default config's Nowledge Mem wiring out of a test
// home. Redirecting the file targets is not enough: the shipped config also carries a
// nowledge_mem_mcp target and an enabled Mem source, so a test that ran `collider apply`
// pushed create_skill into the developer's real Mem and a test that ran `collider collide`
// read their real rulings. 38 draft skills in `nmem skills list` came from exactly
// that. A test home must not be able to reach a running service it did not start.
func disableMemTargets(t *testing.T, raw string) string {
	t.Helper()
	source := `  nowledge_mem:
    enabled: true
    mcp_url: http://127.0.0.1:14242/mcp`
	if !strings.Contains(raw, source) {
		t.Fatal("the default config no longer enables the Mem source; this helper is out of date")
	}
	raw = strings.Replace(raw, source, `  nowledge_mem:
    enabled: false`, 1)
	// The target is removed rather than disabled: config.Validate still demands an
	// mcp_url from a disabled nowledge_mem_mcp target, so leaving one behind would
	// fail every test home for a reason unrelated to what it is testing.
	target := `      - type: nowledge_mem_mcp
        mcp_url: http://127.0.0.1:14242/mcp
        mode: propose_and_check
`
	if !strings.Contains(raw, target) {
		t.Fatal("the default config no longer ships a Mem target; this helper is out of date")
	}
	return strings.Replace(raw, target, "", 1)
}

// A report's `patched` field can be absent — the ops are the contract, the body
// is a convenience. Writing an empty file in that case destroys the skill, so
// the ops are replayed against the bytes on disk instead.
func TestApplyDerivesTheBodyFromOpsWhenTheReportOmitsIt(t *testing.T) {
	home := setupHome(t)
	writeSkill(t, filepath.Join(home, "canonical", "global"), "derive-skill")
	canonical := filepath.Join(home, "canonical", "global", "derive-skill", "SKILL.md")
	report := filepath.Join(home, "reports", "no-body.json")
	body := `{
  "version": "1",
  "collisions": [
    {
      "id": "col_001",
      "skill_name": "derive-skill",
      "collision_type": "missing_guardrail",
      "confidence": 0.9,
      "evidence_refs": [],
      "path": ` + jsonQuote(canonical) + `,
      "patch_ops": [
        {"op": "append_to_section", "file": "SKILL.md", "section_heading": "## Core Rules",
         "content": "- Derived from ops, not from a stored body."}
      ]
    }
  ]
}`
	if err := os.WriteFile(report, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := runCLI(t, "apply", report, "--yes")
	_ = errOut
	if err != nil {
		t.Fatalf("apply: %v\n%s%s", err, out, errOut)
	}
	written, err := os.ReadFile(filepath.Join(home, "canonical", "global", "derive-skill", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(written), "Derived from ops, not from a stored body.") {
		t.Fatalf("canonical body not patched:\n%s", written)
	}
}

// When the report has no body and its ops cannot apply, the run must refuse —
// writing whatever is left (an empty string) would silently delete the skill.
func TestApplyRefusesRatherThanWriteAnEmptyBody(t *testing.T) {
	home := setupHome(t)
	writeSkill(t, filepath.Join(home, "canonical", "global"), "keep-skill")
	canonical := filepath.Join(home, "canonical", "global", "keep-skill", "SKILL.md")
	before, err := os.ReadFile(canonical)
	if err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(home, "reports", "bad-anchor.json")
	body := `{
  "version": "1",
  "collisions": [
    {
      "id": "col_001",
      "skill_name": "keep-skill",
      "collision_type": "missing_guardrail",
      "confidence": 0.9,
      "evidence_refs": [],
      "path": ` + jsonQuote(canonical) + `,
      "patch_ops": [
        {"op": "replace_block", "file": "SKILL.md", "search": "text that is not there", "replace": "- x"}
      ]
    }
  ]
}`
	if err := os.WriteFile(report, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err := runCLI(t, "apply", report, "--yes")
	if err == nil {
		t.Fatalf("expected a refusal, got success:\n%s", out)
	}
	after, readErr := os.ReadFile(canonical)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(after) == 0 || string(after) != string(before) {
		t.Fatalf("canonical changed on a refused apply (%d -> %d bytes)", len(before), len(after))
	}
	if !strings.Contains(out, "refused") || !strings.Contains(out, "search text not found") {
		t.Fatalf("refusal reason missing:\n%s", out)
	}
}

// The patrol notification used to print `collider apply collide-<ts>.json`, and that
// command failed: resolveReport skipped every name containing a dot, so the one
// command the tool told the user to run could not find the report it had just
// written.
func TestReportNameWithADotResolvesInsideReports(t *testing.T) {
	home := setupHome(t)
	path := writeSeedReport(t, home)
	base := filepath.Base(path)

	for _, name := range []string{base, strings.TrimSuffix(base, ".json")} {
		got, err := resolveReport(home, name)
		if err != nil {
			t.Fatalf("resolve %q: %v", name, err)
		}
		if got != path {
			t.Fatalf("resolve %q = %q, want %q", name, got, path)
		}
	}
	// An absolute path is taken as given: the reports directory is a convenience,
	// not a namespace that swallows every other location.
	other := filepath.Join(t.TempDir(), "elsewhere.json")
	if got, _ := resolveReport(home, other); got != other {
		t.Fatalf("an absolute path must be used verbatim, got %q", got)
	}
}

// A report is a file: it can be edited or handed around, and item.Path is taken
// verbatim from it. Without a containment check a crafted report overwrites any file
// this user can write, through the one code path whose whole promise is "a verified
// patch you can trust".
func TestApplyRefusesAReportThatTargetsAFileOutsideCanonical(t *testing.T) {
	home := setupHome(t)
	victim := filepath.Join(t.TempDir(), "victim.txt")
	if err := os.WriteFile(victim, []byte("ORIGINAL\n"), 0o600); err != nil {
		t.Fatalf("seed victim: %v", err)
	}
	report := writeReport(t, home, collide.Accepted{
		Candidate: collide.Candidate{SkillName: "victim", CollisionType: "missing_guardrail", Confidence: 0.95},
		Path:      victim,
		BaseHash:  hashText("ORIGINAL\n"),
		Patched:   "OVERWRITTEN\n",
	})

	out, _, runErr := runCLI(t, "apply", "--report", report, "--yes")
	if runErr == nil {
		t.Fatalf("a report pointing outside canonical/ must not be applied:\n%s", out)
	}
	raw, err := os.ReadFile(victim)
	if err != nil || string(raw) != "ORIGINAL\n" {
		t.Fatalf("the file outside canonical/ was written: %v %q", err, raw)
	}
	if !strings.Contains(out, "outside canonical/") {
		t.Fatalf("the refusal must say why:\n%s", out)
	}
}

// The containment rule itself: a sibling directory whose name merely starts with the
// canonical prefix is outside it, and so is a traversal.
func TestInsideCanonicalBoundary(t *testing.T) {
	// Built with filepath.Join so the same table means the same thing on Windows,
	// where a hand-written "/tmp/..." is not the path this function sees.
	home := filepath.Join(string(filepath.Separator), "home")
	inside := filepath.Join(home, "canonical")
	cases := map[string]bool{
		filepath.Join(inside, "global", "x", "SKILL.md"):        true,
		filepath.Join(inside, "projects", "p", "x", "SKILL.md"): true,
		inside: true,
		filepath.Join(home, "canonical-evil", "x", "SKILL.md"):     false,
		filepath.Join(home, "other", "x", "SKILL.md"):              false,
		filepath.Join(inside, "..", "..", "etc", "passwd"):         false,
		filepath.Join(string(filepath.Separator), "etc", "passwd"): false,
	}
	for path, want := range cases {
		if got := insideCanonical(home, path); got != want {
			t.Fatalf("insideCanonical(%q) = %v, want %v", path, got, want)
		}
	}
}
