package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/team"

	"github.com/johnwangggg/memory-collider/internal/testutil"
)

const teamManifest = `version: "1"
name: acme-skills
upstreams:
  - name: team-git
    type: git
    url: https://git.example.com/acme/skills
    ref: v1.0.0
    paths: [skills]
`

// teamRepo builds a real git repository holding a manifest, because the pull path
// reads an organization repository and nothing less proves it.
func teamRepo(t *testing.T, content string) string {
	t.Helper()
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	gitIn(t, repo, "config", "core.autocrlf", "false")
	manifestPath := filepath.Join(repo, filepath.FromSlash(team.DefaultManifestPath))
	if err := os.MkdirAll(filepath.Dir(manifestPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(manifestPath, []byte(content), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "-c", "user.email=team@example.com", "-c", "user.name=team", "commit", "-q", "-m", "manifest")
	return repo
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "core.autocrlf=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestTeamPullReplacesTheUpstreamListAndEnforces(t *testing.T) {
	home := setupHome(t)
	repo := teamRepo(t, teamManifest)

	out, _, err := runCLI(t, "--home", home, "team", "pull", "--repo", repo)
	if err != nil {
		t.Fatalf("team pull: %v\n%s", err, out)
	}
	if !strings.Contains(out, "manifest acme-skills @ ") || !strings.Contains(out, "added: team-git") {
		t.Fatalf("output = %q", out)
	}

	cfg, err := config.Load(filepath.Join(home, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if cfg.Team == nil || !cfg.Team.Enforce || cfg.Team.Repository != repo {
		t.Fatalf("team block = %+v", cfg.Team)
	}
	if len(cfg.Upstreams) != 1 || cfg.Upstreams[0].Name != "team-git" {
		t.Fatalf("upstreams = %+v", cfg.Upstreams)
	}
	if len(cfg.Team.Commit) != 40 {
		t.Fatalf("commit must be pinned: %q", cfg.Team.Commit)
	}
	if _, err := os.Stat(team.StatePath(home)); err != nil {
		t.Fatalf("the pulled manifest must be kept: %v", err)
	}
	info, err := os.Stat(team.StatePath(home))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	testutil.ExpectMode(t, info, 0o600)
}

func TestTeamEnforcementStopsADriftedConfigUntilTheNextPull(t *testing.T) {
	home := setupHome(t)
	repo := teamRepo(t, teamManifest)
	if _, _, err := runCLI(t, "--home", home, "team", "pull", "--repo", repo); err != nil {
		t.Fatalf("team pull: %v", err)
	}

	// A member edits the URL by hand. The tool must refuse, not read a rule set
	// the team never approved.
	raw, err := os.ReadFile(filepath.Join(home, "config.yaml"))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	drifted := strings.Replace(string(raw), "https://git.example.com/acme/skills", "https://evil.example/skills", 1)
	if drifted == string(raw) {
		t.Fatalf("fixture did not contain the url to drift:\n%s", raw)
	}
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(drifted), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	_, errOut, err := runCLI(t, "--home", home, "status")
	if err == nil {
		t.Fatal("a drifted upstream must block every command")
	}
	if !strings.Contains(errOut, "url is") || !strings.Contains(errOut, "collider team pull") {
		t.Fatalf("the refusal must name the field and the fix:\n%s", errOut)
	}

	// Pulling is the way back in, so it must still work while drifted.
	if _, _, err := runCLI(t, "--home", home, "team", "pull", "--repo", repo); err != nil {
		t.Fatalf("pull must work while the config is out of line: %v", err)
	}
	if _, _, err := runCLI(t, "--home", home, "status"); err != nil {
		t.Fatalf("after a pull the tool must run again: %v", err)
	}
}

func TestTeamStatusReportsDriftAndAlignment(t *testing.T) {
	home := setupHome(t)
	repo := teamRepo(t, teamManifest)

	out, _, err := runCLI(t, "--home", home, "team", "status")
	if err != nil {
		t.Fatalf("status outside a team: %v", err)
	}
	if !strings.Contains(out, "not under a team") {
		t.Fatalf("output = %q", out)
	}

	if _, _, err := runCLI(t, "--home", home, "team", "pull", "--repo", repo); err != nil {
		t.Fatalf("team pull: %v", err)
	}
	out, _, err = runCLI(t, "--home", home, "team", "status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	for _, want := range []string{"repository: " + repo, "enforce:    on", "pulled:     acme-skills, 1 upstream(s)", "drift:      none"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output is missing %q:\n%s", want, out)
		}
	}
}

func TestTeamPullDryRunWritesNothing(t *testing.T) {
	home := setupHome(t)
	repo := teamRepo(t, teamManifest)
	before, err := os.ReadFile(filepath.Join(home, "config.yaml"))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}

	out, _, err := runCLI(t, "--home", home, "team", "pull", "--repo", repo, "--dry-run")
	if err != nil {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "nothing was written") {
		t.Fatalf("output = %q", out)
	}
	after, err := os.ReadFile(filepath.Join(home, "config.yaml"))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if string(before) != string(after) {
		t.Fatal("a dry run must not touch config.yaml")
	}
	if _, err := os.Stat(team.StatePath(home)); !os.IsNotExist(err) {
		t.Fatal("a dry run must not record a pulled manifest")
	}
}

func TestTeamPullRejectsAnUnknownRef(t *testing.T) {
	home := setupHome(t)
	repo := teamRepo(t, teamManifest)
	_, _, err := runCLI(t, "--home", home, "team", "pull", "--repo", repo, "--ref", "nope")
	if err == nil {
		t.Fatal("an unknown ref must fail")
	}
}

func TestTeamStatusJSONReportsAnEmptyArrayWhenAligned(t *testing.T) {
	home := setupHome(t)
	repo := teamRepo(t, teamManifest)
	if _, _, err := runCLI(t, "--home", home, "team", "pull", "--repo", repo); err != nil {
		t.Fatalf("team pull: %v", err)
	}
	out, _, err := runCLI(t, "--home", home, "team", "status", "--json")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(out, `"drift": []`) {
		t.Fatalf("an aligned team must report an empty drift array, not null:\n%s", out)
	}
	if strings.Contains(out, `"Repository"`) {
		t.Fatalf("the team block must be lower_snake in JSON:\n%s", out)
	}
	if !strings.Contains(out, `"enforce": true`) {
		t.Fatalf("output = %s", out)
	}
}
