package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/export"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

func newExportCmd() *cobra.Command {
	var (
		target string
		dir    string
		scope  string
		dryRun bool
		asJSON bool
	)
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Export canonical skills into another tool's source layout",
		Long: "Writes the canonical skills into a layout a static fan-out tool already\n" +
			"understands, so Memory Collider keeps the evidence-based half and hands the\n" +
			"format tail to a tool built for it (设计规格:22).\n\n" +
			"rulesync: <dir>/skills/<name>/SKILL.md with `targets: [\"*\"]`, which is what\n" +
			"`rulesync generate` consumes. Companion files travel with the skill.\n" +
			"Every canonical scope is exported; a name that exists in two scopes is\n" +
			"refused, because the layout is flat and one would overwrite the other.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !export.Targets[target] {
				return withCode(2, "unknown export target %q", target)
			}
			_, home, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			skills, err := canonicalSkills(home, scope)
			if err != nil {
				return withCode(1, "%v", err)
			}
			if len(skills) == 0 {
				// An empty export is still an answer: the document says zero files
				// rather than leaving the consumer with prose it cannot parse.
				if asJSON {
					if err := writeJSON(cmd.OutOrStdout(), map[string]any{
						"target": target, "dir": dir, "dry_run": dryRun, "files": []string{},
					}); err != nil {
						return err
					}
				}
				return withCode(2, "no canonical skill to export; run `collider adopt` first")
			}
			written, err := exportDir(target, dir, skills, dryRun)
			if err != nil {
				return withCode(1, "%v", err)
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{
					"target": target, "dir": dir, "dry_run": dryRun, "files": jsonRows(written),
				})
			}
			out := cmd.OutOrStdout()
			for _, path := range written {
				fmt.Fprintf(out, "%s %s\n", actionWord(dryRun), path)
			}
			suffix := ""
			if dryRun {
				suffix = " (dry run)"
			}
			fmt.Fprintf(out, "%d file(s) for %s%s\n", len(written), target, suffix)
			return nil
		},
	}
	cmd.Flags().StringVar(&target, "target", "rulesync", "export layout (rulesync)")
	cmd.Flags().StringVar(&dir, "dir", export.RulesyncDefaultDir, "destination directory")
	cmd.Flags().StringVar(&scope, "scope", "", "export only one scope (global, project:<id>); default every scope")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the paths without writing")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable list")
	return cmd
}

func exportDir(target, dir string, skills []skill.Skill, dryRun bool) ([]string, error) {
	switch target {
	case "rulesync":
		return export.WriteRulesync(dir, skills, dryRun)
	default:
		return nil, fmt.Errorf("unknown export target %q", target)
	}
}

// canonicalSkills loads every canonical scope. The export layout is flat, so two
// scopes holding a skill of the same name would silently overwrite each other;
// that is refused by name instead.
func canonicalSkills(home, only string) ([]skill.Skill, error) {
	var all []skill.Skill
	origin := map[string]string{}
	scopes := skill.CanonicalScopes(home)
	if only != "" {
		wanted := config.NormalizeScope(only)
		found := false
		for _, scope := range scopes {
			if scope == wanted {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("scope %q has no canonical skills (have: %s)", only, strings.Join(scopes, ", "))
		}
		scopes = []string{wanted}
	}
	for _, scope := range scopes {
		loaded, err := skill.LoadCanonical(home, scope)
		if err != nil {
			return nil, err
		}
		for index := range loaded {
			name := loaded[index].Name
			if earlier, seen := origin[name]; seen {
				return nil, fmt.Errorf("skill %q exists in both %s and %s; the export layout is flat, so rename one or export one scope at a time", name, earlier, scope)
			}
			origin[name] = scope
		}
		all = append(all, loaded...)
	}
	return all, nil
}

func actionWord(dryRun bool) string {
	if dryRun {
		return "would write"
	}
	return "wrote"
}
