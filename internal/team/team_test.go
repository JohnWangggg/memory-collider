package team

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/config"
)

const fixtureManifest = `version: "1"
name: acme-skills
upstreams:
  - name: superpowers
    type: git
    url: https://git.example.com/acme/superpowers
    ref: v2.4.0
    paths: [skills]
  - name: team-vault
    type: local_dir
    path: /srv/team/skills
`

func TestParseRejectsASharedContractViolation(t *testing.T) {
	cases := map[string]string{
		"unknown field":   "version: \"1\"\nname: x\nupstreams:\n  - name: a\n    type: git\n    url: u\n    slack: true\n",
		"wrong version":   "version: \"9\"\nname: x\nupstreams:\n  - name: a\n    type: git\n    url: u\n",
		"no upstreams":    "version: \"1\"\nname: x\nupstreams: []\n",
		"duplicate names": "version: \"1\"\nname: x\nupstreams:\n  - name: a\n    type: git\n    url: u\n  - name: a\n    type: git\n    url: v\n",
		"missing type":    "version: \"1\"\nname: x\nupstreams:\n  - name: a\n    url: u\n",
		// The manifest lands in config.yaml verbatim, and config.yaml is validated on
		// every load: an upstream shape the config rejects would lock the member out
		// of `collider team pull`, the one command that could fix it.
		"unknown type":        "version: \"1\"\nname: x\nupstreams:\n  - name: a\n    type: gti\n    url: u\n",
		"git without url":     "version: \"1\"\nname: x\nupstreams:\n  - name: a\n    type: git\n",
		"local without path":  "version: \"1\"\nname: x\nupstreams:\n  - name: a\n    type: local_dir\n",
		"okf without path":    "version: \"1\"\nname: x\nupstreams:\n  - name: a\n    type: okf\n",
		"raw_url without url": "version: \"1\"\nname: x\nupstreams:\n  - name: a\n    type: raw_url\n",
		"missing name":        "version: \"1\"\nname: x\nupstreams:\n  - type: git\n    url: u\n",
	}
	for name, raw := range cases {
		if _, err := Parse([]byte(raw), "memory.yaml"); err == nil {
			t.Fatalf("%s must be refused", name)
		}
	}
}

func TestParseAcceptsTheFixture(t *testing.T) {
	manifest, err := Parse([]byte(fixtureManifest), "fixture")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if manifest.Name != "acme-skills" || len(manifest.Upstreams) != 2 {
		t.Fatalf("manifest = %+v", manifest)
	}
	if manifest.Upstreams[0].Ref != "v2.4.0" || manifest.Upstreams[1].Type != "local_dir" {
		t.Fatalf("upstreams = %+v", manifest.Upstreams)
	}
}

func TestCompareNamesTheFieldThatMoved(t *testing.T) {
	manifest, err := Parse([]byte(fixtureManifest), "fixture")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	current := append([]config.Upstream{}, manifest.Upstreams...)
	current[0].Ref = "main"
	current[0].Security.AllowScripts = true
	current = append(current, config.Upstream{Name: "personal", Type: "local_dir", Path: "/home/me/skills"})

	drift := Compare(current, manifest.Upstreams)
	if len(drift) != 3 {
		t.Fatalf("drift = %+v", drift)
	}
	joined := ""
	for _, d := range drift {
		joined += d.String() + "\n"
	}
	for _, want := range []string{"superpowers: ref is \"main\"", "security.allow_scripts", "personal: upstreams is \"added\""} {
		if !strings.Contains(joined, want) {
			t.Fatalf("drift must name %q:\n%s", want, joined)
		}
	}
}

func TestCompareReportsAnUpstreamTheManifestDropped(t *testing.T) {
	manifest, err := Parse([]byte(fixtureManifest), "fixture")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	drift := Compare(manifest.Upstreams[1:], manifest.Upstreams)
	if len(drift) != 1 || drift[0].Got != "missing" {
		t.Fatalf("drift = %+v", drift)
	}
}

func TestApplyReplacesAndReportsWhatMoved(t *testing.T) {
	manifest, err := Parse([]byte(fixtureManifest), "fixture")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	cfg := &config.Config{
		Version: config.Version,
		Upstreams: []config.Upstream{
			{Name: "superpowers", Type: "git", URL: "https://old.example/superpowers", Ref: "v1"},
			{Name: "dropped", Type: "local_dir", Path: "/tmp/x"},
		},
	}
	added, updated, removed := Apply(cfg, manifest)
	if len(added) != 1 || added[0] != "team-vault" {
		t.Fatalf("added = %v", added)
	}
	if len(updated) != 1 || updated[0] != "superpowers" {
		t.Fatalf("updated = %v", updated)
	}
	if len(removed) != 1 || removed[0] != "dropped" {
		t.Fatalf("removed = %v", removed)
	}
	if len(cfg.Upstreams) != 2 || cfg.Upstreams[0].Ref != "v2.4.0" {
		t.Fatalf("upstreams = %+v", cfg.Upstreams)
	}
}

func TestVerifyIsSilentWithoutEnforcement(t *testing.T) {
	home := t.TempDir()
	cfg := &config.Config{Team: &config.Team{Repository: "git@example.com:team/skills.git"}}
	if reasons := Verify(cfg, home); len(reasons) != 0 {
		t.Fatalf("disabled enforcement must not block anything: %v", reasons)
	}
}

func TestVerifyBlocksUntilTheManifestIsPulled(t *testing.T) {
	home := t.TempDir()
	cfg := &config.Config{Team: &config.Team{Repository: "git@example.com:team/skills.git", Enforce: true}}
	reasons := Verify(cfg, home)
	if len(reasons) != 1 || !strings.Contains(reasons[0], "run `collider team pull`") {
		t.Fatalf("reasons = %v", reasons)
	}
}

func TestVerifyAcceptsAMatchingListAndRefusesADriftedOne(t *testing.T) {
	home := t.TempDir()
	manifest, err := Parse([]byte(fixtureManifest), "fixture")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := SaveManifest(home, manifest); err != nil {
		t.Fatalf("save: %v", err)
	}
	cfg := &config.Config{
		Team:      &config.Team{Repository: "git@example.com:team/skills.git", Enforce: true},
		Upstreams: append([]config.Upstream{}, manifest.Upstreams...),
	}
	if reasons := Verify(cfg, home); len(reasons) != 0 {
		t.Fatalf("a matching list must run: %v", reasons)
	}

	cfg.Upstreams[0].URL = "https://evil.example/superpowers"
	reasons := Verify(cfg, home)
	if len(reasons) < 2 {
		t.Fatalf("a drifted list must be refused with a pointer to the fix: %v", reasons)
	}
	if !strings.Contains(reasons[0], "url") || !strings.Contains(reasons[len(reasons)-1], "collider team pull") {
		t.Fatalf("reasons = %v", reasons)
	}
}

func TestFetchReadsTheManifestFromAGitRepository(t *testing.T) {
	repo := t.TempDir()
	mustGit(t, repo, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(repo, DefaultManifestPath), fixtureManifest)
	writeFile(t, filepath.Join(repo, "README.md"), "team skills\n")
	mustGit(t, repo, "add", ".")
	mustGit(t, repo, "-c", "user.email=team@example.com", "-c", "user.name=team", "commit", "-q", "-m", "manifest")

	cache := filepath.Join(t.TempDir(), "cache", "team")
	manifest, commit, err := Fetch(repo, "main", "", cache)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if manifest.Name != "acme-skills" || len(commit) != 40 {
		t.Fatalf("manifest = %+v commit = %q", manifest, commit)
	}

	// A second pull reuses the clone instead of failing on a non-empty directory.
	writeFile(t, filepath.Join(repo, DefaultManifestPath), strings.Replace(fixtureManifest, "v2.4.0", "v2.5.0", 1))
	mustGit(t, repo, "add", ".")
	mustGit(t, repo, "-c", "user.email=team@example.com", "-c", "user.name=team", "commit", "-q", "-m", "bump")
	refreshed, secondCommit, err := Fetch(repo, "main", "", cache)
	if err != nil {
		t.Fatalf("second fetch: %v", err)
	}
	if secondCommit == commit {
		t.Fatal("the second pull must move to the new commit")
	}
	if refreshed.Upstreams[0].Ref != "v2.5.0" {
		t.Fatalf("the refreshed manifest must carry the new ref: %+v", refreshed.Upstreams[0])
	}
}

func TestFetchRejectsAManifestPathThatIsNotThere(t *testing.T) {
	repo := t.TempDir()
	mustGit(t, repo, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(repo, "README.md"), "no manifest\n")
	mustGit(t, repo, "add", ".")
	mustGit(t, repo, "-c", "user.email=team@example.com", "-c", "user.name=team", "commit", "-q", "-m", "empty")

	_, _, err := Fetch(repo, "main", "", filepath.Join(t.TempDir(), "team"))
	if err == nil || !strings.Contains(err.Error(), DefaultManifestPath) {
		t.Fatalf("a missing manifest must name the path it looked for: %v", err)
	}
}

func TestFetchChecksOutACommitAndATag(t *testing.T) {
	requireGit(t)
	work := t.TempDir()
	mustGit(t, work, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(work, DefaultManifestPath), fixtureManifest)
	mustGit(t, work, "add", ".")
	mustGit(t, work, "-c", "user.email=team@example.com", "-c", "user.name=team", "commit", "-q", "-m", "manifest")
	mustGit(t, work, "tag", "v1.0.0")
	sha := strings.TrimSpace(gitOutputOrFail(t, work, "rev-parse", "HEAD"))

	bare := filepath.Join(t.TempDir(), "origin.git")
	mustGit(t, t.TempDir(), "init", "-q", "--bare", bare)
	mustGit(t, work, "remote", "add", "origin", bare)
	mustGit(t, work, "push", "-q", "origin", "main", "--tags")

	// A commit is not a branch name, so the shallow branch clone fails and the
	// fallback path has to fetch the ref itself instead of trusting FETCH_HEAD.
	shaCache := filepath.Join(t.TempDir(), "cache")
	manifest, commit, err := Fetch(bare, sha, "", shaCache)
	if err != nil {
		t.Fatalf("fetch by commit: %v", err)
	}
	if commit != sha {
		t.Fatalf("commit = %q, want %q", commit, sha)
	}
	if manifest.Name != "acme-skills" {
		t.Fatalf("manifest = %+v", manifest)
	}

	tagCache := filepath.Join(t.TempDir(), "cache")
	_, tagCommit, err := Fetch(bare, "v1.0.0", "", tagCache)
	if err != nil {
		t.Fatalf("fetch by tag: %v", err)
	}
	if tagCommit != sha {
		t.Fatalf("tag commit = %q, want %q", tagCommit, sha)
	}

	// Reusing a cache for another ref must fetch that ref, not replay the last
	// FETCH_HEAD.
	_, again, err := Fetch(bare, "v1.0.0", "", shaCache)
	if err != nil {
		t.Fatalf("second fetch by tag on a reused cache: %v", err)
	}
	if again != sha {
		t.Fatalf("commit = %q, want %q", again, sha)
	}
}

func TestFetchFollowsTheRepositoryTheCallerAsksFor(t *testing.T) {
	requireGit(t)
	repo := func(name string) string {
		dir := t.TempDir()
		mustGit(t, dir, "init", "-q", "-b", "main")
		raw := strings.Replace(fixtureManifest, "acme-skills", name, 1)
		writeFile(t, filepath.Join(dir, DefaultManifestPath), raw)
		mustGit(t, dir, "add", ".")
		mustGit(t, dir, "-c", "user.email=team@example.com", "-c", "user.name=team", "commit", "-q", "-m", name)
		return dir
	}
	first, second := repo("first-skills"), repo("second-skills")

	cache := filepath.Join(t.TempDir(), "cache")
	if manifest, _, err := Fetch(first, "main", "", cache); err != nil || manifest.Name != "first-skills" {
		t.Fatalf("first fetch: %+v %v", manifest, err)
	}
	// The cache still names the first repository as origin; switching --repo must
	// move origin too, or the second fetch reads the old team's manifest.
	manifest, _, err := Fetch(second, "main", "", cache)
	if err != nil {
		t.Fatalf("second fetch: %v", err)
	}
	if manifest.Name != "second-skills" {
		t.Fatalf("the cache still reads the previous repository: %+v", manifest)
	}
}

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
}

func gitOutputOrFail(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitOutput(dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

func writeFile(t *testing.T, path, content string) {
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
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}
