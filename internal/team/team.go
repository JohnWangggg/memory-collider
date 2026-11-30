// Package team enforces an organization's upstream list.
//
// 团队协作模式 (设计规格:521) fixes the upstreams at the organization level: a
// member contributes rules upward, but does not get to quietly widen what their
// local Memory Collider reads. The manifest lives in the organization's own repository
// and `collider team pull` is the only way it changes; every command then re-checks the
// working config against the pulled copy, so editing config.yaml by hand is a
// change the tool refuses to run with rather than one it never notices.
package team

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/paths"
)

// DefaultManifestPath is where the organization keeps the list.
const DefaultManifestPath = ".memory-collider/upstreams.yaml"

// ManifestVersion is the only manifest schema this build reads.
const ManifestVersion = "1"

// Manifest is the organization's authoritative upstream list.
type Manifest struct {
	Version   string            `yaml:"version"`
	Name      string            `yaml:"name"`
	Upstreams []config.Upstream `yaml:"upstreams"`
}

// Load reads and validates a manifest file.
func Load(path string) (Manifest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, err
	}
	return Parse(raw, path)
}

// Parse decodes a manifest. Unknown fields are errors: a manifest is a shared
// contract, and a typo in it must not silently drop an upstream for everyone.
func Parse(raw []byte, origin string) (Manifest, error) {
	decoder := yaml.NewDecoder(strings.NewReader(string(raw)))
	decoder.KnownFields(true)
	var manifest Manifest
	if err := decoder.Decode(&manifest); err != nil {
		return Manifest{}, fmt.Errorf("%s: %w", origin, err)
	}
	if manifest.Version != ManifestVersion {
		return Manifest{}, fmt.Errorf("%s: version %q, want %q", origin, manifest.Version, ManifestVersion)
	}
	if len(manifest.Upstreams) == 0 {
		return Manifest{}, fmt.Errorf("%s: no upstreams: an enforced team with nothing to read is a configuration mistake", origin)
	}
	seen := make(map[string]bool, len(manifest.Upstreams))
	for index, up := range manifest.Upstreams {
		field := fmt.Sprintf("upstreams[%d]", index)
		if up.Name == "" {
			return Manifest{}, fmt.Errorf("%s: %s.name is required", origin, field)
		}
		if seen[up.Name] {
			return Manifest{}, fmt.Errorf("%s: %s.name duplicates %q", origin, field, up.Name)
		}
		seen[up.Name] = true
		// The manifest is applied straight into config.yaml, and config.yaml is
		// validated on every load. A member whose leader shipped `type: gti` would be
		// locked out of the very command that fixes it, so the whole config-level
		// rule set for an upstream is enforced here, before anything is written.
		switch up.Type {
		case "git":
			if up.URL == "" {
				return Manifest{}, fmt.Errorf("%s: %s.url is required for a git upstream", origin, field)
			}
		case "local_dir", "okf":
			if up.Path == "" {
				return Manifest{}, fmt.Errorf("%s: %s.path is required for a %s upstream", origin, field, up.Type)
			}
		case "raw_url":
			if up.URL == "" {
				return Manifest{}, fmt.Errorf("%s: %s.url is required for a raw_url upstream", origin, field)
			}
		case "":
			return Manifest{}, fmt.Errorf("%s: %s.type is required (git | local_dir | raw_url | okf)", origin, field)
		default:
			return Manifest{}, fmt.Errorf("%s: %s.type is unknown %q (want git, local_dir, raw_url or okf)", origin, field, up.Type)
		}
	}
	return manifest, nil
}

// Drift is one difference between the working config and the manifest.
type Drift struct {
	Name  string `json:"name"`
	Field string `json:"field"`
	Want  string `json:"want"`
	Got   string `json:"got"`
}

func (d Drift) String() string {
	return fmt.Sprintf("%s: %s is %q, the organization manifest says %q", d.Name, d.Field, d.Got, d.Want)
}

// Compare reports how the working upstreams differ from the manifest. The
// comparison is field by field so the refusal can name the field a member
// changed instead of demanding they re-read the whole list.
func Compare(current, manifest []config.Upstream) []Drift {
	want := make(map[string]config.Upstream, len(manifest))
	for _, up := range manifest {
		want[up.Name] = up
	}
	got := make(map[string]config.Upstream, len(current))
	for _, up := range current {
		got[up.Name] = up
	}

	var drift []Drift
	for _, name := range sortedNames(want) {
		expected := want[name]
		actual, present := got[name]
		if !present {
			drift = append(drift, Drift{Name: name, Field: "upstreams", Want: "present", Got: "missing"})
			continue
		}
		drift = append(drift, diffFields(expected, actual)...)
	}
	for _, name := range sortedNames(got) {
		if _, present := want[name]; present {
			continue
		}
		drift = append(drift, Drift{Name: name, Field: "upstreams", Want: "absent", Got: "added"})
	}
	return drift
}

// diffFields compares every field that decides what text Memory Collider reads.
func diffFields(want, got config.Upstream) []Drift {
	var drift []Drift
	check := func(field, expected, actual string) {
		if expected != actual {
			drift = append(drift, Drift{Name: want.Name, Field: field, Want: expected, Got: actual})
		}
	}
	check("type", want.Type, got.Type)
	check("url", want.URL, got.URL)
	check("ref", want.Ref, got.Ref)
	check("path", want.Path, got.Path)
	check("paths", strings.Join(want.Paths, ","), strings.Join(got.Paths, ","))
	check("tags", strings.Join(want.Tags, ","), strings.Join(got.Tags, ","))
	if want.Security.AllowScripts != got.Security.AllowScripts {
		drift = append(drift, Drift{
			Name:  want.Name,
			Field: "security.allow_scripts",
			Want:  fmt.Sprint(want.Security.AllowScripts),
			Got:   fmt.Sprint(got.Security.AllowScripts),
		})
	}
	return drift
}

func sortedNames(byName map[string]config.Upstream) []string {
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Apply replaces the working upstream list with the manifest's and reports what
// moved, so `collider team pull` can be reviewed like a diff instead of a blind write.
func Apply(cfg *config.Config, manifest Manifest) (added, updated, removed []string) {
	current := make(map[string]config.Upstream, len(cfg.Upstreams))
	for _, up := range cfg.Upstreams {
		current[up.Name] = up
	}

	merged := make([]config.Upstream, 0, len(manifest.Upstreams))
	for _, want := range manifest.Upstreams {
		have, present := current[want.Name]
		switch {
		case !present:
			added = append(added, want.Name)
		case !reflect.DeepEqual(have, want):
			updated = append(updated, want.Name)
		}
		merged = append(merged, want)
	}
	for _, name := range sortedNames(current) {
		if !containsName(manifest.Upstreams, name) {
			removed = append(removed, name)
		}
	}
	cfg.Upstreams = merged
	return added, updated, removed
}

func containsName(upstreams []config.Upstream, name string) bool {
	for _, up := range upstreams {
		if up.Name == name {
			return true
		}
	}
	return false
}

// StatePath is the pulled copy every command checks against. It is deliberately
// not config.yaml: the config is what a member edits, and a check that reads its
// own input cannot detect that input changing.
func StatePath(home string) string {
	return filepath.Join(home, "state", "team-manifest.yaml")
}

// SaveManifest writes the pulled copy at 0600.
func SaveManifest(home string, manifest Manifest) error {
	raw, err := yaml.Marshal(manifest)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(StatePath(home)), 0o700); err != nil {
		return err
	}
	return paths.WriteSecretFile(StatePath(home), raw)
}

// LoadState reads the pulled copy. A missing file is not an error here: Verify
// turns it into a specific message.
func LoadState(home string) (Manifest, error) {
	return Load(StatePath(home))
}

// Verify returns the reasons the working config may not be used under an enforced
// team. An empty result means "run".
func Verify(cfg *config.Config, home string) []string {
	if cfg.Team == nil || !cfg.Team.Enforce {
		return nil
	}
	if cfg.Team.Repository == "" {
		return []string{"team: team.enforce is on but team.repository is empty; run `collider team pull --repo <url>`"}
	}
	manifest, err := LoadState(home)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []string{"team: no pulled manifest at " + StatePath(home) + "; run `collider team pull`"}
		}
		return []string{fmt.Sprintf("team: %v", err)}
	}
	var reasons []string
	for _, drift := range Compare(cfg.Upstreams, manifest.Upstreams) {
		reasons = append(reasons, "team: "+drift.String())
	}
	if len(reasons) > 0 {
		reasons = append(reasons, "the upstream list is set by "+cfg.Team.Repository+"; run `collider team pull` to accept it, or ask the organization to change the manifest")
	}
	return reasons
}

// Fetch clones or updates the organization repository and reads the manifest.
func Fetch(repo, ref, manifestPath, cacheDir string) (Manifest, string, error) {
	if repo == "" {
		return Manifest{}, "", errors.New("no repository: pass --repo or set team.repository")
	}
	if ref == "" {
		ref = "main"
	}
	if manifestPath == "" {
		manifestPath = DefaultManifestPath
	}
	if err := os.MkdirAll(filepath.Dir(cacheDir), 0o700); err != nil {
		return Manifest{}, "", err
	}

	if _, err := os.Stat(filepath.Join(cacheDir, ".git")); err != nil {
		err = cloneAt(repo, ref, cacheDir)
		if err != nil {
			return Manifest{}, "", err
		}
	} else if err := refreshAt(repo, ref, cacheDir); err != nil {
		return Manifest{}, "", err
	}

	commit, err := gitOutput(cacheDir, "rev-parse", "HEAD")
	if err != nil {
		return Manifest{}, "", fmt.Errorf("resolve HEAD: %w", err)
	}
	manifest, err := Load(filepath.Join(cacheDir, filepath.FromSlash(manifestPath)))
	if err != nil {
		return Manifest{}, "", fmt.Errorf("%s: %w", manifestPath, err)
	}
	return manifest, strings.TrimSpace(commit), nil
}

// cloneAt prefers the cheap shallow branch clone. A tag or a commit is not a
// branch name, so it falls back to a clone of the default branch plus an
// explicit fetch of the requested ref.
func cloneAt(repo, ref, cacheDir string) error {
	if err := runGit("", "clone", "--depth", "1", "--branch", ref, "--no-checkout", "--", repo, cacheDir); err == nil {
		if err := runGit(cacheDir, "checkout", "--detach"); err != nil {
			return fmt.Errorf("checkout %s: %w", ref, err)
		}
		return nil
	}
	// A failed clone can leave a half-written directory behind; `git clone` into
	// an existing non-empty path refuses, so clear it before the second attempt.
	if err := os.RemoveAll(cacheDir); err != nil {
		return err
	}
	if err := runGit("", "clone", "--filter=blob:none", "--no-checkout", "--", repo, cacheDir); err != nil {
		return fmt.Errorf("clone %s: %w", repo, err)
	}
	return checkoutRef(cacheDir, ref)
}

// refreshAt re-fetches one ref into an existing clone, after making sure it
// reads from the repository the caller asked for and not the one the cache was
// first cloned from.
func refreshAt(repo, ref, cacheDir string) error {
	if err := setRemote(cacheDir, repo); err != nil {
		return err
	}
	return checkoutRef(cacheDir, ref)
}

// checkoutRef fetches ref from origin and checks out what was fetched. It does
// not reuse whatever FETCH_HEAD a previous run left behind, because a fresh
// clone has none and a stale one is the wrong commit.
func checkoutRef(cacheDir, ref string) error {
	// `--` ends the option list so a ref that starts with a dash is a ref and
	// never a git flag.
	if err := runGit(cacheDir, "fetch", "--depth", "1", "origin", "--", ref); err != nil {
		return fmt.Errorf("fetch %s: %w", ref, err)
	}
	if err := runGit(cacheDir, "checkout", "--detach", "FETCH_HEAD"); err != nil {
		return fmt.Errorf("checkout %s: %w", ref, err)
	}
	return nil
}

// setRemote points origin at repo, so switching --repo reuses the cache without
// silently reading the previous repository out of it.
func setRemote(cacheDir, repo string) error {
	current, err := gitOutput(cacheDir, "remote", "get-url", "origin")
	if err == nil && strings.TrimSpace(current) == repo {
		return nil
	}
	if err != nil {
		err = runGit(cacheDir, "remote", "add", "origin", "--", repo)
	} else {
		err = runGit(cacheDir, "remote", "set-url", "origin", "--", repo)
	}
	if err != nil {
		return fmt.Errorf("point the cache at %s: %w", repo, err)
	}
	return nil
}

func runGit(dir string, args ...string) error {
	_, err := gitOutput(dir, args...)
	return err
}

func gitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(exitErr.Stderr)))
		}
		return "", err
	}
	return string(out), nil
}
