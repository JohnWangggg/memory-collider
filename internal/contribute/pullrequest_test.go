package contribute

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSlugHandlesEveryRemoteShape(t *testing.T) {
	cases := map[string]string{
		"git@github.com:acme/skills.git":            "acme/skills",
		"https://github.com/acme/skills.git":        "acme/skills",
		"https://github.com/acme/skills":            "acme/skills",
		"ssh://git@github.com/acme/skills.git":      "acme/skills",
		"git@gitlab.example.com:group/sub/repo.git": "sub/repo",
		"/srv/team/skills":                          "team/skills",
		`C:\srv\team\skills.git`:                    "team/skills",
		"":                                          "",
	}
	for remote, want := range cases {
		if got := ParseSlug(remote); got != want {
			t.Fatalf("ParseSlug(%q) = %q, want %q", remote, got, want)
		}
	}
}

func TestCommandLineIsCopyPasteable(t *testing.T) {
	request := PullRequest{Apply: []string{"gh", "pr", "create", "--body-file", "/tmp/a b/PULL_REQUEST.md", "--title", "fix: it's broken"}}
	line := request.CommandLine()
	if !strings.Contains(line, `'/tmp/a b/PULL_REQUEST.md'`) {
		t.Fatalf("a path with a space must be quoted:\n%s", line)
	}
	if !strings.Contains(line, `'fix: it'\''s broken'`) {
		t.Fatalf("a quote must be escaped, not dropped:\n%s", line)
	}
}

func TestPullTitleComesFromTheBodyHeading(t *testing.T) {
	entry := Entry{Dir: "systematic-debugging", Body: "## systematic-debugging: add the missing guardrail\n\n### Root cause\n"}
	if got := PullTitle(entry); got != "systematic-debugging: add the missing guardrail" {
		t.Fatalf("title = %q", got)
	}
	if got := PullTitle(Entry{Dir: "x", Body: "no heading\n"}); got != "Memory Collider: x" {
		t.Fatalf("fallback title = %q", got)
	}
}

func TestCommitRefusesASummaryPatchAndLeavesTheRepoAlone(t *testing.T) {
	repo := remoteRepo(t)
	entry := fixtureEntry()
	entry.Applicable = false

	err := Commit(entry, Plan{Checkout: repo, Base: "main"})
	if err == nil || !strings.Contains(err.Error(), "cannot merge") {
		t.Fatalf("an inapplicable patch must be refused with a reason: %v", err)
	}
	if branches := gitLines(t, repo, "branch", "--format=%(refname:short)"); len(branches) != 1 {
		t.Fatalf("a refused commit must not leave a branch behind: %v", branches)
	}
}

func TestCommitWritesThePatchedSkillOnItsOwnBranch(t *testing.T) {
	repo := remoteRepo(t)
	entry := fixtureEntry()
	plan := Plan{Checkout: repo, Subdir: entry.Dir, Branch: "memory-collider/" + entry.Dir, Base: "main"}

	if err := Commit(entry, plan); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if branch := gitLines(t, repo, "rev-parse", "--abbrev-ref", "HEAD"); branch[0] != plan.Branch {
		t.Fatalf("HEAD = %v", branch)
	}
	got, err := os.ReadFile(filepath.Join(repo, entry.Dir, "SKILL.md"))
	if err != nil {
		t.Fatalf("read committed skill: %v", err)
	}
	if string(got) != entry.Patched {
		t.Fatalf("committed body = %q, want %q", got, entry.Patched)
	}
	// The commit must stand on the base branch, not on top of unrelated work.
	if parents := gitLines(t, repo, "rev-list", "--count", plan.Branch); parents[0] != "2" {
		t.Fatalf("the branch must hold exactly the base commit plus the patch: %v", parents)
	}
	if subject := gitLines(t, repo, "log", "-1", "--format=%s"); !strings.Contains(subject[0], entry.Dir) {
		t.Fatalf("commit subject = %v", subject)
	}

	// A second contribution for another skill must not disturb the first branch.
	other := fixtureEntry()
	other.Dir = "other-skill"
	if err := Commit(other, Plan{Checkout: repo, Subdir: "other-skill", Branch: "memory-collider/other-skill", Base: "main"}); err != nil {
		t.Fatalf("second commit: %v", err)
	}
	// The base still holds the pre-patch skill, so the second branch must show that
	// body rather than the first contribution's rewrite.
	base, err := os.ReadFile(filepath.Join(repo, entry.Dir, "SKILL.md"))
	if err != nil {
		t.Fatalf("read base skill: %v", err)
	}
	if strings.Contains(string(base), "verbatim") {
		t.Fatal("the second branch must start from the base, not from the first contribution")
	}
}

func TestPrepareNeedsARemoteAndAnApplicablePatch(t *testing.T) {
	repo := remoteRepo(t)
	entry := fixtureEntry()

	if _, err := Prepare(entry, Plan{Checkout: repo}, "/tmp/body.md", ""); err == nil {
		t.Fatal("a checkout without an origin remote cannot name a repository")
	}
	if err := runGit(repo, "remote", "add", "origin", "git@github.com:acme/skills.git"); err != nil {
		t.Fatalf("add remote: %v", err)
	}
	request, err := Prepare(entry, Plan{Checkout: repo, Base: "main"}, "/tmp/body.md", "")
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if request.Slug != "acme/skills" || request.Base != "main" || request.Branch != "memory-collider/"+entry.Dir {
		t.Fatalf("request = %+v", request)
	}
	if request.Apply[0] != "gh" || !containsPair(request.Apply, "--repo", "acme/skills") {
		t.Fatalf("apply = %v", request.Apply)
	}

	entry.Applicable = false
	if _, err := Prepare(entry, Plan{Checkout: repo}, "/tmp/body.md", ""); err == nil {
		t.Fatal("a summary patch must never reach gh")
	}
}

func containsPair(argv []string, flag, value string) bool {
	for index := 0; index+1 < len(argv); index++ {
		if argv[index] == flag && argv[index+1] == value {
			return true
		}
	}
	return false
}

// fixtureEntry is a contribution whose patch is a real diff against the repo's
// committed SKILL.md, so Commit produces a reviewable file.
func fixtureEntry() Entry {
	patched := "---\nname: systematic-debugging\ndescription: Debug by evidence\n---\n## Core Rules\n- Read the failing output verbatim before editing.\n"
	return Entry{
		Dir:        "systematic-debugging",
		PatchFile:  "SKILL.patch",
		BodyFile:   "PULL_REQUEST.md",
		Patch:      "--- a/SKILL.md\n+++ b/SKILL.md\n@@ -1,4 +1,4 @@\n",
		Applicable: true,
		Body:       "## systematic-debugging: add the missing guardrail\n\n### Root cause\n\ntool_error_loop.\n",
		Patched:    patched,
	}
}

// remoteRepo is a git checkout on main holding the pre-patch skill, with one
// commit, so a contribution has a base to branch from.
func remoteRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	mustGit(t, repo, "init", "-q", "-b", "main")
	mustGit(t, repo, "config", "core.autocrlf", "false")
	write(t, filepath.Join(repo, "systematic-debugging", "SKILL.md"),
		"---\nname: systematic-debugging\ndescription: Debug by evidence\n---\n## Core Rules\n- Read the failing output first.\n")
	write(t, filepath.Join(repo, "README.md"), "acme skills\n")
	mustGit(t, repo, "add", ".")
	mustGit(t, repo, "-c", "user.email=team@example.com", "-c", "user.name=team", "commit", "-q", "-m", "base")
	return repo
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "core.autocrlf=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func gitLines(t *testing.T, dir string, args ...string) []string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "core.autocrlf=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

// repoOnBranch is a checkout whose default branch is not main, with an origin
// holding that branch. It exists because "main" is a habit, not a fact.
func repoOnBranch(t *testing.T, branch string) (repo, origin string) {
	t.Helper()
	repo = t.TempDir()
	mustGit(t, repo, "init", "-q", "-b", branch)
	mustGit(t, repo, "config", "core.autocrlf", "false")
	write(t, filepath.Join(repo, "systematic-debugging", "SKILL.md"),
		"---\nname: systematic-debugging\ndescription: Debug by evidence\n---\n## Core Rules\n- Read the failing output first.\n")
	write(t, filepath.Join(repo, "README.md"), "acme skills\n")
	mustGit(t, repo, "add", ".")
	mustGit(t, repo, "-c", "user.email=team@example.com", "-c", "user.name=team", "commit", "-q", "-m", "base")

	ownerDir := filepath.Join(t.TempDir(), "acme")
	if err := os.MkdirAll(ownerDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	origin = filepath.Join(ownerDir, "skills.git")
	mustGit(t, ownerDir, "init", "-q", "--bare", "--initial-branch="+branch, origin)
	mustGit(t, repo, "remote", "add", "origin", origin)
	mustGit(t, repo, "push", "-q", "origin", branch)
	mustGit(t, repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/"+branch)
	return repo, origin
}

func TestRemoteReadsANonMainDefaultBranch(t *testing.T) {
	repo, _ := repoOnBranch(t, "trunk")

	slug, branch, err := Remote(repo)
	if err != nil {
		t.Fatalf("remote: %v", err)
	}
	if slug != "acme/skills" {
		t.Fatalf("slug = %q", slug)
	}
	// gh is not required to know this: origin/HEAD already says it.
	if branch != "trunk" {
		t.Fatalf("default branch = %q, want trunk", branch)
	}
}

func TestCommitBranchesFromTheRemoteDefaultBranch(t *testing.T) {
	repo, _ := repoOnBranch(t, "trunk")
	entry := fixtureEntry()
	plan := Plan{Checkout: repo, Subdir: entry.Dir, Branch: "memory-collider/" + entry.Dir}

	// No Base: the plan has to find the default branch itself.
	if err := Commit(entry, plan); err != nil {
		t.Fatalf("commit: %v", err)
	}
	parent := gitLines(t, repo, "rev-parse", "HEAD~1")[0]
	tip := gitLines(t, repo, "rev-parse", "refs/remotes/origin/trunk")[0]
	if parent != tip {
		t.Fatalf("the branch must start at origin/trunk (%s), not at %s", tip, parent)
	}
}

func TestPushPublishesTheBranchAndNamesItOnFailure(t *testing.T) {
	repo, origin := repoOnBranch(t, "trunk")
	const branch = "memory-collider/systematic-debugging"
	mustGit(t, repo, "checkout", "-q", "-b", branch)
	write(t, filepath.Join(repo, "systematic-debugging", "SKILL.md"), fixtureEntry().Patched)
	mustGit(t, repo, "add", ".")
	mustGit(t, repo, "-c", "user.email=t@e.c", "-c", "user.name=t", "commit", "-q", "-m", "contribute")

	if err := Push(repo, branch); err != nil {
		t.Fatalf("push: %v", err)
	}
	if got := gitLines(t, repo, "--git-dir="+origin, "branch", "--list", branch); len(got) != 1 || !strings.Contains(got[0], branch) {
		t.Fatalf("the branch must exist on origin: %v", got)
	}
	if tracking := gitLines(t, repo, "rev-parse", "--abbrev-ref", branch+"@{upstream}"); tracking[0] != "origin/"+branch {
		t.Fatalf("push must set the upstream: %v", tracking)
	}

	mustGit(t, repo, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing.git"))
	err := Push(repo, branch)
	if err == nil {
		t.Fatal("a push that never reached origin must fail")
	}
	for _, want := range []string{branch, "not pushed"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the failure must name the branch and the missing push (%q missing): %v", want, err)
		}
	}
}

func TestCommitRefusesADirtyWorktreeInsteadOfResettingIt(t *testing.T) {
	repo := remoteRepo(t)
	// Uncommitted work is the user's; a branch switch that discards it is theft.
	write(t, filepath.Join(repo, "README.md"), "acme skills\nlocal edit in progress\n")

	entry := fixtureEntry()
	err := Commit(entry, Plan{Checkout: repo, Subdir: entry.Dir, Base: "main"})
	if err == nil {
		t.Fatal("a dirty worktree must be refused")
	}
	for _, want := range []string{"uncommitted", "git stash"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the refusal must say how to keep the work (%q missing): %v", want, err)
		}
	}
	if branch := gitLines(t, repo, "rev-parse", "--abbrev-ref", "HEAD"); branch[0] != "main" {
		t.Fatalf("a refused commit must not move HEAD: %v", branch)
	}
	if branches := gitLines(t, repo, "branch", "--format=%(refname:short)"); len(branches) != 1 {
		t.Fatalf("a refused commit must not leave a branch behind: %v", branches)
	}
	kept, err := os.ReadFile(filepath.Join(repo, "README.md"))
	if err != nil {
		t.Fatalf("read README: %v", err)
	}
	if !strings.Contains(string(kept), "local edit in progress") {
		t.Fatalf("the uncommitted edit was destroyed: %q", kept)
	}
}
