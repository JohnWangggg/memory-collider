package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/upstream"
)

func newSyncCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Fetch subscribed upstreams, pin them in lockfile.json, snapshot Base bytes",
		Long: "Fetch every configured upstream (git sparse, local_dir, raw_url with ETag),\n" +
			"snapshot each skill's Base bytes into cache/bases, pin commit/etag/file hashes\n" +
			"in lockfile.json, and scan upstream text for hidden unicode, prompt override,\n" +
			"pipe-to-shell and secret exfiltration patterns. Blocking findings exit 2.",
		RunE: runSync,
	}
	cmd.Flags().String("only", "", "sync a single upstream by name")
	cmd.Flags().Bool("json", false, "emit the sync report as JSON")
	cmd.Flags().Bool("diff", false, "print only the upstream movement (skills added/changed/removed) instead of every skill")
	return cmd
}

func runSync(cmd *cobra.Command, _ []string) error {
	cfg, home, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	only, err := cmd.Flags().GetString("only")
	if err != nil {
		return err
	}
	asJSON, err := cmd.Flags().GetBool("json")
	if err != nil {
		return err
	}
	asDiff, err := cmd.Flags().GetBool("diff")
	if err != nil {
		return err
	}
	if len(cfg.Upstreams) == 0 {
		// An empty run is still a run: a consumer that parses the document must
		// get an array, not nothing, before the non-zero exit explains why.
		if asJSON {
			if err := writeJSON(cmd.OutOrStdout(), syncDocument{Upstreams: []map[string]any{}, DryRun: false}); err != nil {
				return err
			}
		}
		return withCode(2, "no upstreams configured: add upstreams[] to %s", paths.ConfigFile(home))
	}
	release, err := lockRun(home, false)
	if err != nil {
		return withCode(1, "%v", err)
	}
	defer release()

	// The lockfile is rewritten by Sync, so the comparison base has to be read first:
	// `--diff` answers "what moved since the state I reviewed", not "since two seconds ago".
	before, err := upstream.LoadLockfile(paths.LockfileFile(home))
	if err != nil {
		return withCode(2, "%s: %v", paths.LockfileFile(home), err)
	}
	results, lock, syncErr := upstream.Sync(cfg, home, only)
	if syncErr != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "ERROR: %s\n", syncErr)
	}

	out := cmd.OutOrStdout()
	diffs := make([]upstream.UpstreamDiff, 0, len(results))
	for _, res := range results {
		if res.Error != nil {
			continue
		}
		diffs = append(diffs, upstream.Diff(before, res.Fetched))
	}

	if asJSON {
		bases, _ := skill.LoadBases(home)
		byUpstream := map[string][]skill.Skill{}
		for _, b := range bases {
			byUpstream[strings.ToLower(b.Upstream)] = append(byUpstream[strings.ToLower(b.Upstream)], b)
		}
		payload := make([]map[string]any, 0, len(results))
		for _, res := range results {
			row := map[string]any{
				"upstream":     res.Fetched.Name,
				"type":         res.Fetched.Type,
				"commit":       res.Fetched.Commit,
				"skills":       len(res.Fetched.Skills),
				"etag":         res.Fetched.ETag,
				"not_modified": res.Fetched.NotModified,
				"alerts":       res.Alerts,
				"quarantined":  res.Quarantined,
				"error":        syncErrorText(res.Error),
			}
			if upSkills := byUpstream[strings.ToLower(res.Fetched.Name)]; len(upSkills) > 0 {
				g := skill.AnalyzePack(upSkills)
				row["pack_graph"] = map[string]any{
					"hubs":           g.Hubs,
					"leaves":         g.Leaves,
					"coupled_skills": g.CoupledSkills,
				}
			}
			payload = append(payload, row)
		}
		// One object rather than a bare array: the document has room to grow
		// (dry_run now, a summary later) without breaking every consumer.
		if err := writeJSON(out, syncDocument{Upstreams: jsonRows(payload), DryRun: false}); err != nil {
			return err
		}
	} else if asDiff {
		moved := 0
		for _, d := range diffs {
			if d.Empty() {
				continue
			}
			moved++
			fmt.Fprint(out, upstream.Summarize(d))
		}
		if moved == 0 {
			fmt.Fprintln(out, "no upstream movement: every skill matches the pinned lockfile")
		}
	} else {
		for _, res := range results {
			if res.Error != nil {
				fmt.Fprintf(out, "  FAIL  %-20s %v\n", res.Fetched.Name, res.Error)
				continue
			}
			rev := res.Fetched.Commit
			if rev == "" {
				rev = "local"
			} else {
				rev = rev[:min(8, len(rev))]
			}
			note := ""
			if res.Fetched.NotModified {
				note = " (not modified)"
			}
			fmt.Fprintf(out, "  OK    %-20s %-10s %-10s %d skill(s)%s\n", res.Fetched.Name, res.Fetched.Type, rev, len(res.Fetched.Skills), note)
			for _, skill := range res.Fetched.Skills {
				fmt.Fprintf(out, "          %-28s %d file(s)  base: %s\n",
					skill.Name, len(skill.Files), relHome(upstream.BaseDir(home, res.Fetched.Name, skill.Name)))
			}
			for _, name := range res.Quarantined {
				fmt.Fprintf(out, "          %-28s QUARANTINED: blocking security finding, nothing written to disk\n", name)
			}
		}
		var alerts []upstream.Alert
		for _, res := range results {
			alerts = append(alerts, res.Alerts...)
		}
		if len(alerts) > 0 {
			fmt.Fprintf(out, "\nSecurity findings (%d):\n", len(alerts))
			for _, a := range alerts {
				mark := "warn"
				if a.Blocking {
					mark = "BLOCK"
				}
				fmt.Fprintf(out, "  %-5s %s/%s %s: %s\n", mark, a.Skill, a.File, a.Kind, a.Detail)
			}
		}
		if syncErr == nil && lock != nil {
			fmt.Fprintf(out, "\nlockfile: %s (%d upstream(s))\n", paths.LockfileFile(home), len(lock.Upstreams))
		} else {
			// Either Sync could not reach the lockfile stage, or Save failed and the
			// in-memory lock never reached disk; both are "not written" here.
			fmt.Fprintf(out, "\nlockfile: not written\n")
		}
	}

	blocking, failed := 0, 0
	for _, res := range results {
		if res.Error != nil {
			failed++
		}
		for _, alert := range res.Alerts {
			if alert.Blocking {
				blocking++
			}
		}
	}
	if failed > 0 {
		return withCode(2, "%d upstream(s) failed to sync", failed)
	}
	if blocking > 0 {
		return withCode(2, "%d blocking security finding(s): the affected skills were quarantined (not written to disk); review them, then either acknowledge the kind in upstreams[].security.acknowledge or remove the upstream", blocking)
	}
	if syncErr != nil {
		// A lockfile that could not be written means the next run re-fetches
		// everything. Exit 0 would tell cron the pin is in place.
		return withCode(1, "sync did not finish: %v (no lockfile was written, so the next run re-fetches everything)", syncErr)
	}
	return nil
}

// relHome shortens a path against the user's real home. It used to hardcode
// `~/.memory-collider`, which printed the wrong place for anyone running with
// MEMORY_COLLIDER_HOME or --home outside their home directory.
func relHome(path string) string {
	userHome, err := os.UserHomeDir()
	if err != nil || userHome == "" {
		return path
	}
	rel, err := filepath.Rel(userHome, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	return "~/" + filepath.ToSlash(rel)
}

// syncDocument is the one shape `collider sync --json` emits, empty run included.
type syncDocument struct {
	Upstreams []map[string]any `json:"upstreams"`
	DryRun    bool             `json:"dry_run"`
}

// syncErrorText keeps `error` out of the document when a row succeeded, and
// its literal message when it did not.
func syncErrorText(err error) any {
	if err == nil {
		return nil
	}
	return err.Error()
}
