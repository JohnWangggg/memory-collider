package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/upstream"
)

const prSkill = `---
name: my-debug
description: Debug by evidence
---
## Core Rules
- Reproduce the failure.
`

// prFixture builds a home holding a report with one accepted collision whose
// canonical skill is on disk, plus an upstream checkout with an origin remote.
func prFixture(t *testing.T) (home, report, checkout string) {
	t.Helper()
	home = setupHome(t)
	base := filepath.Join(home, "canonical", "global", "my-debug", "SKILL.md")
	writeFileIn(t, base, prSkill)

	patched := strings.Replace(prSkill, "- Reproduce the failure.", "- Reproduce the failure.\n- Read the failing output verbatim before editing.", 1)
	item := collide.Accepted{
		ID: "col_001",
		Candidate: collide.Candidate{
			SkillName:     "my-debug",
			CollisionType: "missing_guardrail",
			Confidence:    0.92,
			Rationale:     "Stage 2 proposed a guardrail for tool_error_loop.",
			EvidenceRefs:  []collide.EvidenceRef{{ClusterID: "fc_001", ThreadID: "omp-1", VerbatimQuote: "别猜了，先看日志"}},
			PatchOps:      []patch.Op{{Op: "append_to_section", SectionHeading: "## Core Rules", Content: "- Read the failing output verbatim before editing."}},
		},
		Path:     base,
		BaseHash: patch.Hash(prSkill),
		Patched:  patched,
		Diff:     "--- base\n+++ patched\n@@ 4 -> 5\n- Read the failing output first.\n+ Read the failing output verbatim first.\n",
	}
	report = writeReport(t, home, item)

	checkout = t.TempDir()
	gitRun(t, checkout, "init", "-q", "-b", "main")
	gitRun(t, checkout, "config", "core.autocrlf", "false")
	writeFileIn(t, filepath.Join(checkout, "README.md"), "acme skills\n")
	gitRun(t, checkout, "add", ".")
	gitRun(t, checkout, "-c", "user.email=t@e.c", "-c", "user.name=t", "commit", "-q", "-m", "base")
	gitRun(t, checkout, "remote", "add", "origin", "git@github.com:acme/skills.git")
	return home, report, checkout
}

func TestContributePRCommitsAndPrintsTheCommand(t *testing.T) {
	home, report, checkout := prFixture(t)

	out, errOut, err := runCLI(t, "--home", home, "contribute", report, "--pr", checkout)
	if err != nil {
		t.Fatalf("contribute --pr: %v\n%s%s", err, out, errOut)
	}
	for _, want := range []string{"committed on memory-collider/my-debug in " + checkout, "target: acme/skills (main <- memory-collider/my-debug)", "open the request with:", "gh pr create --repo acme/skills"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output is missing %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "--body-file") {
		t.Fatalf("the command must point at the audited body:\n%s", out)
	}
	bodyPath := strings.TrimSpace(strings.Split(strings.Split(out, "--body-file ")[1], "\n")[0])
	bodyPath = strings.Trim(bodyPath, "'")
	body, err := os.ReadFile(bodyPath)
	if err != nil {
		t.Fatalf("read the command's body file %q: %v", bodyPath, err)
	}
	if !strings.Contains(string(body), "missing_guardrail") || strings.Contains(string(body), "别猜了") {
		t.Fatalf("the body must name the rule and not the turn:\n%s", body)
	}

	// The patch must be a real commit, and the branch must not be the user's.
	if branch := strings.TrimSpace(gitRun(t, checkout, "rev-parse", "--abbrev-ref", "HEAD")); branch != "memory-collider/my-debug" {
		t.Fatalf("HEAD = %q", branch)
	}
	committed, err := os.ReadFile(filepath.Join(checkout, "my-debug", "SKILL.md"))
	if err != nil {
		t.Fatalf("read committed skill: %v", err)
	}
	if !strings.Contains(string(committed), "verbatim") {
		t.Fatalf("committed body = %q", committed)
	}
	// Nothing from the session may reach the checkout.
	if strings.Contains(string(committed), "别猜了") {
		t.Fatal("the evidence quote leaked into the checkout")
	}
	if _, err := os.Stat(filepath.Join(home, "contributions")); err != nil {
		t.Fatalf("the artifacts must still be written beside the checkout: %v", err)
	}
}

func TestContributePRRequiresOneCollisionAndACheckout(t *testing.T) {
	home, report, checkout := prFixture(t)

	_, _, err := runCLI(t, "--home", home, "contribute", report, "--open")
	if err == nil || !strings.Contains(err.Error(), "--open needs --pr") {
		t.Fatalf("--open without --pr must refuse: %v", err)
	}
	_, _, err = runCLI(t, "--home", home, "contribute", report, "--pr", filepath.Join(checkout, "nope"))
	if err == nil || !strings.Contains(err.Error(), "not a git checkout") {
		t.Fatalf("a bad checkout must name itself: %v", err)
	}
}

func TestContributePRRefusesMoreThanOneCollision(t *testing.T) {
	home, _, checkout := prFixture(t)
	item := collide.Accepted{ID: "col_001", Candidate: collide.Candidate{SkillName: "my-debug", CollisionType: "missing_guardrail", Confidence: 0.9}}
	other := collide.Accepted{ID: "col_002", Candidate: collide.Candidate{SkillName: "other", CollisionType: "trigger_mismatch", Confidence: 0.8}}
	report := writeReport(t, home, item, other)

	_, _, err := runCLI(t, "--home", home, "contribute", report, "--pr", checkout)
	if err == nil || !strings.Contains(err.Error(), "pass --id") {
		t.Fatalf("two collisions must demand --id: %v", err)
	}
	if branches := gitRun(t, checkout, "branch", "--format=%(refname:short)"); strings.Contains(branches, "memory-collider/") {
		t.Fatalf("a refused contribution must not touch the checkout: %s", branches)
	}
}

func TestContributePRAfterApplyStillCarriesARealDiff(t *testing.T) {
	home, report, checkout := prFixture(t)
	// The user applies the collision first. The canonical file then holds the
	// patched bytes: it no longer hashes to BaseHash, and the report's base exists
	// only in the backup that apply wrote.
	if out, errOut, err := runCLI(t, "--home", home, "apply", report, "--yes"); err != nil {
		t.Fatalf("apply: %v\n%s%s", err, out, errOut)
	}
	dir := t.TempDir()
	out, errOut, err := runCLI(t, "--home", home, "contribute", report, "--pr", checkout, "--dir", dir)
	if err != nil {
		t.Fatalf("contribute --pr after apply: %v\n%s%s", err, out, errOut)
	}
	patchText, err := os.ReadFile(filepath.Join(dir, "my-debug", "SKILL.patch"))
	if err != nil {
		t.Fatalf("read patch: %v", err)
	}
	if strings.Contains(string(patchText), "not an applicable patch") {
		t.Fatalf("the base must come from the apply history, not be given up on:\n%s", patchText)
	}
	for _, want := range []string{"--- a/SKILL.md", "+++ b/SKILL.md", "+- Read the failing output verbatim before editing."} {
		if !strings.Contains(string(patchText), want) {
			t.Fatalf("the patch is not a real diff against the pre-apply base (%q missing):\n%s", want, patchText)
		}
	}
	committed, err := os.ReadFile(filepath.Join(checkout, "my-debug", "SKILL.md"))
	if err != nil {
		t.Fatalf("read committed skill: %v", err)
	}
	if !strings.Contains(string(committed), "verbatim") {
		t.Fatalf("committed body = %q", committed)
	}
}

func TestContributePRUsesTheUpstreamSubdirectory(t *testing.T) {
	home, report, checkout := prFixture(t)
	writeLockfile(t, home, "fixture-up", "my-debug", "skills/my-debug")
	item := readAccepted(t, report)
	item.Upstream = "fixture-up"
	report = writeReport(t, home, item)

	out, errOut, err := runCLI(t, "--home", home, "contribute", report, "--pr", checkout)
	if err != nil {
		t.Fatalf("contribute --pr: %v\n%s%s", err, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(checkout, "skills", "my-debug", "SKILL.md")); err != nil {
		t.Fatalf("the commit must land in the upstream's own directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(checkout, "my-debug")); !os.IsNotExist(err) {
		t.Fatalf("a second copy of the skill must not be added at the root: %v", err)
	}
}

func TestContributeOpenPushesTheBranchFirst(t *testing.T) {
	home, report, checkout := prFixture(t)
	remote := bareRepo(t, "acme", "skills.git")
	gitRun(t, checkout, "remote", "set-url", "origin", remote)
	gitRun(t, checkout, "push", "-q", "origin", "main")
	// A clone records origin/HEAD and origin/main; this fixture has to say so
	// explicitly, or Prepare would ask gh for the default branch and leave the
	// network.
	gitRun(t, checkout, "update-ref", "refs/remotes/origin/main", "HEAD")
	gitRun(t, checkout, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")

	logPath := filepath.Join(t.TempDir(), "gh.log")
	bin := t.TempDir()
	// The fake gh checks the branch on the remote before it reports success, so a
	// push that happens after `gh pr create` is a failure here.
	shScript := "#!/bin/sh\n" +
		"if ! git --git-dir=" + remote + " rev-parse --verify memory-collider/my-debug >/dev/null 2>&1; then echo missing-branch >> " + logPath + "; fi\n" +
		"printf '%s\\n' \"$*\" >> " + logPath + "\n" +
		"echo https://github.com/acme/skills/pull/1\n"
	batScript := "@echo off\r\n" +
		"set \"LOG=" + logPath + "\"\r\n" +
		"git --git-dir=\"" + remote + "\" rev-parse --verify memory-collider/my-debug >nul 2>&1 || echo missing-branch>>\"%LOG%\"\r\n" +
		"echo %*>>\"%LOG%\"\r\n" +
		"echo https://github.com/acme/skills/pull/1\r\n"
	writeFakeGH(t, bin, shScript, batScript)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	out, errOut, err := runCLI(t, "--home", home, "contribute", report, "--pr", checkout, "--open")
	if err != nil {
		t.Fatalf("contribute --open: %v\n%s%s", err, out, errOut)
	}
	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("the prepared command must run: %v", err)
	}
	if strings.Contains(string(log), "missing-branch") {
		t.Fatalf("gh ran before the branch reached the remote:\n%s", log)
	}
	if !strings.Contains(string(log), "pr create") {
		t.Fatalf("gh was not asked to create the request:\n%s", log)
	}
	if branches := gitRun(t, checkout, "--git-dir="+remote, "branch", "--list", "memory-collider/my-debug"); !strings.Contains(branches, "memory-collider/my-debug") {
		t.Fatalf("the branch must exist on origin: %q", branches)
	}
	if !strings.Contains(out, "opened https://github.com/acme/skills/pull/1") {
		t.Fatalf("the URL must be reported: %q", out)
	}
}

func TestContributeOpenFailsLoudlyWhenThePushFails(t *testing.T) {
	home, report, checkout := prFixture(t)
	gitRun(t, checkout, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing.git"))
	gitRun(t, checkout, "update-ref", "refs/remotes/origin/main", "HEAD")
	gitRun(t, checkout, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	logPath := filepath.Join(t.TempDir(), "gh.log")
	bin := t.TempDir()
	writeFakeGH(t, bin,
		"#!/bin/sh\necho ran >> "+logPath+"\n",
		"@echo off\r\necho ran>>\""+logPath+"\"\r\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	out, errOut, err := runCLI(t, "--home", home, "contribute", report, "--pr", checkout, "--open")
	if err == nil {
		t.Fatalf("an unpublished branch cannot become a pull request:\n%s%s", out, errOut)
	}
	if !strings.Contains(err.Error(), "memory-collider/my-debug") || !strings.Contains(err.Error(), "not pushed") {
		t.Fatalf("the failure must name the branch: %v", err)
	}
	if raw, statErr := os.ReadFile(logPath); statErr == nil {
		t.Fatalf("gh must not run when the branch never reached the remote (log %q, err %v):\n%s%s", raw, err, out, errOut)
	}
}

// writeFakeGH installs the command in the form the host can execute: a shell
// script on POSIX, a batch file on Windows (where chmod has no meaning).
func writeFakeGH(t *testing.T, bin, shScript, batScript string) {
	t.Helper()
	name := "gh"
	body := shScript
	if runtime.GOOS == "windows" {
		name = "gh.bat"
		body = batScript
	}
	path := filepath.Join(bin, name)
	writeFileIn(t, path, body)
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatalf("chmod gh: %v", err)
		}
	}
}

// writeLockfile pins one skill of one upstream, the way `collider sync` records the
// layout the files were fetched from.
func writeLockfile(t *testing.T, home, name, skill, path string) {
	t.Helper()
	lock := &upstream.Lockfile{Version: "1", Upstreams: map[string]upstream.LockEntry{
		name: {FetchedAt: "2026-01-01T00:00:00Z", Skills: map[string]upstream.LockSkill{
			skill: {Path: path, Hash: map[string]string{"SKILL.md": "00"}},
		}},
	}}
	if err := lock.Save(paths.LockfileFile(home)); err != nil {
		t.Fatalf("save lockfile: %v", err)
	}
}

// readAccepted reads back the single collision a fixture report carries.
func readAccepted(t *testing.T, reportPath string) collide.Accepted {
	t.Helper()
	raw, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	var report collide.Report
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatalf("parse report: %v", err)
	}
	if len(report.Accepted) != 1 {
		t.Fatalf("fixture report carries %d collisions", len(report.Accepted))
	}
	return report.Accepted[0]
}

// bareRepo returns a bare repository path laid out as owner/repo, so its URL
// parses to the slug acme/skills.
func bareRepo(t *testing.T, owner, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), owner)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(dir, name)
	gitRun(t, dir, "init", "-q", "--bare", path)
	return path
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "core.autocrlf=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func writeFileIn(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
}
