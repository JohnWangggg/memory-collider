package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/contribute"
	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/upstream"
)

func newContributeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "contribute [report]",
		Short: "Turn a reviewed collision into a team pull request with the evidence stripped",
		Long: "Write one pull request per accepted collision: the abstracted rule, the\n" +
			"abstracted root cause, and nothing that ties it to a real session.\n\n" +
			"A team PR is read by colleagues and lives in a shared repository, so the\n" +
			"conversation that produced the rule must not travel with it: no verbatim\n" +
			"quotes, no thread ids, no project names. The generator refuses a\n" +
			"contribution that still contains one rather than shipping a scrubbed\n" +
			"approximation.",
		Args: cobra.MaximumNArgs(1),
		RunE: runContribute,
	}
	cmd.Flags().String("id", "", "only contribute this collision id")
	cmd.Flags().String("dir", "", "output directory (default <home>/contributions)")
	cmd.Flags().String("repo", "", "upstream repository URL written into the pull request body")
	cmd.Flags().Bool("dry-run", false, "print the artifacts without writing them")
	cmd.Flags().Bool("json", false, "emit a machine-readable summary")
	cmd.Flags().String("pr", "", "commit into this upstream checkout and prepare a gh pr create against it")
	cmd.Flags().String("branch", "", "branch to carry the patch (default memory-collider/<skill>)")
	cmd.Flags().String("base", "", "branch to open the request against (default the upstream default branch)")
	cmd.Flags().Bool("open", false, "run gh pr create after committing (a public act: off by default)")
	return cmd
}

func runContribute(cmd *cobra.Command, args []string) error {
	_, home, err := loadConfig(cmd)
	if err != nil {
		return err
	}

	reportPath := ""
	if len(args) == 1 {
		reportPath = args[0]
	}
	if reportPath == "" || reportPath == "latest" {
		reportPath, err = newestReport(home)
		if err != nil {
			return withCode(2, "%v", err)
		}
	} else if reportPath, err = resolveReport(home, reportPath); err != nil {
		return withCode(2, "%v", err)
	}

	report, err := collide.LoadReport(reportPath)
	if err != nil {
		return withCode(2, "read %s: %v", reportPath, err)
	}
	if len(report.Accepted) == 0 {
		// A report with nothing accepted is the normal outcome of a clean round,
		// not a failure: say so on stdout and exit 0.
		fmt.Fprintf(cmd.OutOrStdout(), "nothing to contribute: %s holds no accepted collision\n", filepath.Base(reportPath))
		return nil
	}

	idFlag, _ := cmd.Flags().GetString("id")
	repo, _ := cmd.Flags().GetString("repo")
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	asJSON, _ := cmd.Flags().GetBool("json")
	checkout, _ := cmd.Flags().GetString("pr")
	branch, _ := cmd.Flags().GetString("branch")
	baseBranch, _ := cmd.Flags().GetString("base")
	openPR, _ := cmd.Flags().GetBool("open")

	if openPR && checkout == "" {
		return withCode(2, "--open needs --pr <checkout>: a pull request is opened from a repository, not from a report")
	}

	selected := report.Accepted
	if idFlag != "" {
		selected, err = selectCollisions(report.Accepted, idFlag)
		if err != nil {
			return withCode(2, "%v", err)
		}
	}
	if checkout != "" && len(selected) > 1 {
		return withCode(2, "%d collision(s) selected; a pull request takes one collision: pass --id", len(selected))
	}

	// Build everything before writing anything: a refusal on the third collision
	// must not leave the first two in a directory that looks complete.
	var entries []contribute.Entry
	for _, item := range selected {
		entry, buildErr := contribute.Build(collide.Report{Clusters: report.Clusters}, item, baseBody(home, item), repoOptions(repo))
		if buildErr != nil {
			return withCode(1, "%v", buildErr)
		}
		entries = append(entries, entry)
	}

	dir, _ := cmd.Flags().GetString("dir")
	if dir == "" {
		dir = filepath.Join(home, "contributions", contributionStamp())
	}

	// The pull-request path runs before any output: an early return for --json
	// would otherwise write the artifacts and silently never commit them.
	var request *contribute.PullRequest
	if checkout != "" && !dryRun {
		prepared, commitErr := commitContribution(cmd, entries[0], contribute.Plan{
			Checkout: checkout,
			Subdir:   contributionSubdir(home, selected[0], entries[0].Dir),
			Branch:   branch,
			Base:     baseBranch,
		}, dir)
		if commitErr != nil {
			return commitErr
		}
		request = &prepared
	}

	if asJSON {
		payload, marshalErr := json.MarshalIndent(map[string]any{
			"report":        reportPath,
			"dir":           dir,
			"dry_run":       dryRun,
			"contributions": entries,
			"checkout":      checkout,
			"pull_request":  request,
		}, "", "  ")
		if marshalErr != nil {
			return withCode(1, "encode: %v", marshalErr)
		}
		fmt.Fprintln(cmd.OutOrStdout(), string(payload))
		return nil
	}

	out := cmd.OutOrStdout()
	for _, entry := range entries {
		if dryRun {
			fmt.Fprintf(out, "--- %s\n%s\n", filepath.Join(dir, entry.Dir, entry.BodyFile), entry.Body)
			continue
		}
		for _, file := range contribute.Files([]contribute.Entry{entry}) {
			target := filepath.Join(dir, file.Path)
			// A contribution is a public artifact, not a secret: 0644 so a
			// contributor can open it in an editor or attach it to a PR.
			if err := writePublicFile(target, []byte(file.Content)); err != nil {
				return withCode(1, "write %s: %v", target, err)
			}
			fmt.Fprintf(out, "wrote %s\n", target)
		}
	}
	if dryRun {
		fmt.Fprintf(out, "%s for %d collision(s); nothing was written.\n", contribute.Count(entries), len(entries))
		return nil
	}
	fmt.Fprintf(out, "%d contribution(s) in %s\n", len(entries), dir)

	if request == nil {
		fmt.Fprintln(out, "review both files, then open the pull request against the upstream repository:")
		fmt.Fprintln(out, "  collider contribute <report> --id <id> --pr <upstream checkout> [--open]")
		return nil
	}
	return reportPullRequest(cmd, *request, checkout, openPR)
}

// commitContribution commits the patch into the upstream checkout and prepares the
// gh call. The body file is written first, so a request that cannot be opened never
// leaves a branch behind.
func commitContribution(cmd *cobra.Command, entry contribute.Entry, plan contribute.Plan, dir string) (contribute.PullRequest, error) {
	bodyPath := filepath.Join(dir, entry.Dir, entry.BodyFile)
	if _, err := os.Stat(bodyPath); err != nil {
		if err := writePublicFile(bodyPath, []byte(entry.Body)); err != nil {
			return contribute.PullRequest{}, withCode(1, "write %s: %v", bodyPath, err)
		}
	}
	request, err := contribute.Prepare(entry, plan, bodyPath, "")
	if err != nil {
		return contribute.PullRequest{}, withCode(1, "%v", err)
	}
	if err := contribute.Commit(entry, plan); err != nil {
		return contribute.PullRequest{}, withCode(1, "%v", err)
	}
	return request, nil
}

// reportPullRequest prints what was committed and either prints the command or
// runs it. Printing first is the whole safety story for --open.
func reportPullRequest(cmd *cobra.Command, request contribute.PullRequest, checkout string, open bool) error {
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "committed on %s in %s\n", request.Branch, checkout)
	fmt.Fprintf(out, "target: %s (%s <- %s)\n", request.Slug, request.Base, request.Branch)
	if !open {
		fmt.Fprintln(out, "open the request with:")
		fmt.Fprintln(out, "  "+request.CommandLine())
		return nil
	}
	// gh builds the request from a branch on the remote, so the branch has to be
	// there before the command runs.
	if err := contribute.Push(checkout, request.Branch); err != nil {
		return withCode(1, "%v", err)
	}
	url, err := contribute.Open(checkout, request)
	if err != nil {
		return withCode(1, "%v", err)
	}
	fmt.Fprintf(out, "opened %s\n", url)
	return nil
}

// baseBody reads the pre-patch skill body, but only when it hashes to the base
// the collision recorded. Anything else is a stale snapshot, and a diff against a
// stale base would not apply.
//
// The live canonical file is the cheap answer and the wrong one after `collider apply`:
// it then holds the patched bytes, and the only copy of the base left is the
// backup that apply itself wrote. That is why the history is consulted second.
func baseBody(home string, item collide.Accepted) string {
	if item.Path == "" || item.BaseHash == "" {
		return ""
	}
	if raw, err := os.ReadFile(item.Path); err == nil && patch.Hash(string(raw)) == item.BaseHash {
		return string(raw)
	}
	return baseFromHistory(home, item)
}

// baseFromHistory finds the base in the run that replaced it. `collider apply` records
// the stamp in state/applied.jsonl and the pre-apply bytes in
// history/<stamp>/files/NNN/SKILL.md, so a contribution generated after an apply
// can still carry a diff a maintainer can apply.
func baseFromHistory(home string, item collide.Accepted) string {
	rows := readJSONL[appliedEntry](filepath.Join(home, "state", "applied.jsonl"))
	for index := len(rows) - 1; index >= 0; index-- {
		row := rows[index]
		if row.Skill != item.SkillName || row.PreviousHash != item.BaseHash {
			continue
		}
		manifest, err := readManifest(home, row.At)
		if err != nil {
			continue
		}
		file, ok := manifest.find(item.SkillName, "canonical")
		if !ok || file.Backup == "" {
			continue
		}
		raw, err := os.ReadFile(file.Backup)
		if err != nil || patch.Hash(string(raw)) != item.BaseHash {
			continue
		}
		return string(raw)
	}
	return ""
}

// contributionSubdir is where the upstream keeps this skill, e.g. "skills/foo".
// The report names the skill, not its directory, and a commit written to the
// checkout root would add a second copy of a skill that already lives elsewhere.
// The lockfile is the record of that layout: sync writes it, and it is the only
// place the upstream path survives.
func contributionSubdir(home string, item collide.Accepted, fallback string) string {
	if item.Upstream != "" {
		if lock, err := upstream.LoadLockfile(paths.LockfileFile(home)); err == nil {
			if entry, ok := lock.Upstreams[item.Upstream]; ok {
				if skill, ok := entry.Skills[item.SkillName]; ok {
					if subdir := strings.Trim(path.Clean(filepath.ToSlash(skill.Path)), "/"); subdir != "" && subdir != "." {
						return subdir
					}
				}
			}
		}
	}
	return fallback
}

func repoOptions(repo string) contribute.Options {
	return contribute.Options{RepoURL: repo}
}

func selectCollisions(items []collide.Accepted, id string) ([]collide.Accepted, error) {
	for _, item := range items {
		if item.ID == id {
			return []collide.Accepted{item}, nil
		}
	}
	var available []string
	for _, item := range items {
		available = append(available, item.ID)
	}
	return nil, fmt.Errorf("no collision %q in this report (available: %s)", id, strings.Join(available, ", "))
}

// contributionStamp is a UTC directory name, the same shape history/ uses.
func contributionStamp() string {
	return nowStamp()
}

// writePublicFile writes a 0644 file through a temp name so a partial write
// never leaves a truncated pull request behind.
func writePublicFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
