package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/team"
)

func newTeamCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "team",
		Short: "Operate under an organization's enforced upstream list",
		Long: "A team fixes the upstream subscriptions in its own repository so every\n" +
			"member collides against the same rules. `collider team pull` reads that manifest\n" +
			"and `team.enforce` makes every other command refuse to run while the\n" +
			"working config differs from it.",
	}
	cmd.AddCommand(newTeamPullCmd(), newTeamStatusCmd())
	return cmd
}

func newTeamPullCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pull",
		Short: "Read the organization manifest and make it the working upstream list",
		RunE:  runTeamPull,
	}
	cmd.Flags().String("repo", "", "organization repository (defaults to team.repository)")
	cmd.Flags().String("ref", "", "branch, tag or commit (defaults to team.ref, then main)")
	cmd.Flags().String("manifest", "", "path to the manifest inside the repository")
	cmd.Flags().Bool("dry-run", false, "print what would change without writing config.yaml")
	cmd.Flags().Bool("json", false, "emit a machine-readable summary")
	return cmd
}

func runTeamPull(cmd *cobra.Command, _ []string) error {
	// No enforcement here: pulling is how a member gets back in line, so it must
	// work while the working config is still out of line.
	cfg, home, err := loadConfigUnmanaged(cmd)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()

	repo, _ := cmd.Flags().GetString("repo")
	ref, _ := cmd.Flags().GetString("ref")
	manifestPath, _ := cmd.Flags().GetString("manifest")
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	asJSON, _ := cmd.Flags().GetBool("json")

	if cfg.Team != nil {
		if repo == "" {
			repo = cfg.Team.Repository
		}
		if ref == "" {
			ref = cfg.Team.Ref
		}
		if manifestPath == "" {
			manifestPath = cfg.Team.ManifestPath
		}
	}
	if repo == "" {
		return withCode(2, "no organization repository: pass --repo <url> or set team.repository in config.yaml")
	}

	cacheDir := filepath.Join(home, "cache", "team")
	manifest, commit, err := team.Fetch(repo, ref, manifestPath, cacheDir)
	if err != nil {
		return withCode(1, "read the organization manifest: %v", err)
	}

	added, updated, removed := team.Apply(cfg, manifest)
	state := teamEntry(cfg)
	state.Repository = repo
	state.Ref = refOrDefault(ref)
	state.ManifestPath = manifestPathOrDefault(manifestPath)
	state.Commit = commit
	cfg.Team = state

	// The writes happen before either rendering, so the JSON document can carry
	// `written` and the summary lines never append themselves to it.
	written := false
	if !dryRun {
		if err := config.Save(cfg, paths.ConfigFile(home)); err != nil {
			return withCode(1, "write %s: %v", paths.ConfigFile(home), err)
		}
		if err := team.SaveManifest(home, manifest); err != nil {
			return withCode(1, "save the pulled manifest: %v", err)
		}
		written = true
	}

	if asJSON {
		return writeJSON(out, map[string]any{
			"repository": repo,
			"ref":        state.Ref,
			"commit":     commit,
			"manifest":   manifestPathOrDefault(manifestPath),
			"name":       manifest.Name,
			"upstreams":  len(manifest.Upstreams),
			"added":      added,
			"updated":    updated,
			"removed":    removed,
			"dry_run":    dryRun,
			"written":    written,
		})
	}
	fmt.Fprintf(out, "manifest %s @ %s (%s)\n", manifest.Name, shortCommit(commit), state.Ref)
	for _, up := range manifest.Upstreams {
		fmt.Fprintf(out, "  %-16s %s %s\n", up.Name, up.Type, upstreamTarget(up))
	}
	printChange(out, "added", added)
	printChange(out, "updated", updated)
	printChange(out, "removed", removed)
	if len(added)+len(updated)+len(removed) == 0 {
		fmt.Fprintln(out, "  no change: the working upstream list already matches")
	}
	if dryRun {
		fmt.Fprintln(out, "nothing was written.")
		return nil
	}
	fmt.Fprintf(out, "config.yaml: %d upstream(s) from %s; enforcement %s\n", len(manifest.Upstreams), repo, enforcementWord(cfg.Team))
	fmt.Fprintln(out, "run `collider sync` to fetch the snapshots.")
	return nil
}

func newTeamStatusCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show the organization manifest and any drift from it",
		RunE:  runTeamStatus,
	}
	cmd.Flags().Bool("json", false, "emit a machine-readable summary")
	return cmd
}

func runTeamStatus(cmd *cobra.Command, _ []string) error {
	cfg, home, err := loadConfigUnmanaged(cmd)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	asJSON, _ := cmd.Flags().GetBool("json")

	var drift []team.Drift
	manifest, stateErr := team.LoadState(home)
	if cfg.Team != nil && stateErr == nil {
		drift = team.Compare(cfg.Upstreams, manifest.Upstreams)
	}
	if drift == nil {
		// An aligned team has no drift, and JSON says that with [] rather than
		// null: a consumer cannot tell an empty answer from a missing one.
		drift = []team.Drift{}
	}

	if asJSON {
		return writeJSON(out, map[string]any{
			"team":       cfg.Team,
			"manifest":   manifest.Name,
			"upstreams":  len(manifest.Upstreams),
			"pulled":     stateErr == nil,
			"drift":      drift,
			"state_file": team.StatePath(home),
		})
	}

	if cfg.Team == nil || cfg.Team.Repository == "" {
		fmt.Fprintln(out, "not under a team: set team.repository and run `collider team pull --repo <url>`")
		return nil
	}
	fmt.Fprintf(out, "repository: %s\n", cfg.Team.Repository)
	fmt.Fprintf(out, "ref:        %s\n", refOrDefault(cfg.Team.Ref))
	fmt.Fprintf(out, "commit:     %s\n", shortCommit(cfg.Team.Commit))
	fmt.Fprintf(out, "enforce:    %s\n", enforcementWord(cfg.Team))
	if stateErr != nil {
		fmt.Fprintf(out, "pulled:     no (%v)\n", stateErr)
		fmt.Fprintln(out, "run `collider team pull` to accept the organization manifest")
		return nil
	}
	fmt.Fprintf(out, "pulled:     %s, %d upstream(s)\n", manifest.Name, len(manifest.Upstreams))
	if len(drift) == 0 {
		fmt.Fprintln(out, "drift:      none, the working upstream list matches")
		return nil
	}
	fmt.Fprintf(out, "drift:      %d difference(s)\n", len(drift))
	for _, d := range drift {
		fmt.Fprintf(out, "  %s\n", d)
	}
	fmt.Fprintln(out, "run `collider team pull` to accept the organization manifest")
	return nil
}

func printChange(out io.Writer, label string, names []string) {
	if len(names) == 0 {
		return
	}
	fmt.Fprintf(out, "  %s: %s\n", label, strings.Join(names, ", "))
}

func upstreamTarget(up config.Upstream) string {
	switch up.Type {
	case "local_dir", "okf":
		return up.Path
	}
	return up.URL
}

func enforcementWord(t *config.Team) string {
	if t != nil && t.Enforce {
		return "on"
	}
	return "off"
}

func teamEntry(cfg *config.Config) *config.Team {
	if cfg.Team != nil {
		copied := *cfg.Team
		return &copied
	}
	// A pull implies the team owns the list: a member who ran it wants the
	// organization's set, and leaving enforcement off would make the manifest
	// advisory while it looks authoritative.
	return &config.Team{Enforce: true}
}

func refOrDefault(ref string) string {
	if ref == "" {
		return "main"
	}
	return ref
}

func manifestPathOrDefault(path string) string {
	if path == "" {
		return team.DefaultManifestPath
	}
	return path
}

func shortCommit(commit string) string {
	if commit == "" {
		return "(never pulled)"
	}
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}

// loadConfigUnmanaged reads config.yaml without the team check, for the commands
// that exist to fix a team violation.
func loadConfigUnmanaged(cmd *cobra.Command) (*config.Config, string, error) {
	home, err := resolveHome(cmd)
	if err != nil {
		return nil, "", err
	}
	cfgPath := paths.ConfigFile(home)
	if _, err := os.Stat(cfgPath); err != nil {
		return nil, home, withCode(2, "%s not found: run `collider init`", cfgPath)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, home, withCode(2, "%v", err)
	}
	problems := cfg.Validate()
	for _, p := range problems {
		fmt.Fprintf(cmd.ErrOrStderr(), "  %s\n", p)
	}
	if config.HasErrors(problems) {
		return nil, home, withCode(2, "%s has %d blocking problem(s)", cfgPath, countErrors(problems))
	}
	return cfg, home, nil
}
