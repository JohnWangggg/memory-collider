package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/trigger"
)

func newInitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Probe the environment, inventory local skills, write config.yaml",
		Long: "Probe the environment, inventory local skills and symlinks, then write the\n" +
			"~/.memory-collider layout (0700 dirs, 0600 files). Refuses to overwrite an existing\n" +
			"config unless --force is given.",
		RunE: runInit,
	}
	cmd.Flags().Bool("force", false, "overwrite an existing config.yaml")
	return cmd
}

func runInit(cmd *cobra.Command, _ []string) error {
	home, err := resolveHome(cmd)
	if err != nil {
		return err
	}
	force, err := cmd.Flags().GetBool("force")
	if err != nil {
		return err
	}

	cfgPath := paths.ConfigFile(home)
	if _, statErr := os.Stat(cfgPath); statErr == nil && !force {
		return withCode(2, "%s already exists (use --force to overwrite)", cfgPath)
	}

	if err := paths.EnsureLayout(home); err != nil {
		return err
	}

	cfg := config.Default(home)

	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Memory Collider home: %s\n", home)

	// Inventory the local skill directories so the report reflects reality.
	skillsDir := config.ExpandPath("~/.claude/skills")
	skills, symlinks := inventorySkills(skillsDir)
	fmt.Fprintf(out, "Claude Code skills: %s (%d skill(s), %d symlink(s))\n", skillsDir, len(skills), len(symlinks))
	for _, link := range symlinks {
		fmt.Fprintf(out, "  symlink %s -> %s (policy: skip_with_warning)\n", link.name, link.target)
	}
	if len(symlinks) > 0 {
		fmt.Fprintf(out, "  note: managed symlinks are skipped, not rewritten; `collider adopt <path>` takes one over\n")
	}

	if err := config.Save(cfg, cfgPath); err != nil {
		return err
	}
	fmt.Fprintf(out, "wrote %s (0600)\n", cfgPath)

	// --force rewrites config.yaml; it must never rewrite the hand-written
	// dictionary. A user's terms deleted by an init are data loss with no undo,
	// and silently skipping it would leave them thinking the default was applied.
	dictPath := paths.RedactionFile(home)
	// Any surprise other than "no file" keeps the file: an unreadable directory is
	// not permission to overwrite what is inside it.
	if _, statErr := os.Lstat(dictPath); statErr == nil || !os.IsNotExist(statErr) {
		fmt.Fprintf(out, "  kept %s: an existing redaction dictionary is never overwritten (edit it by hand)\n", dictPath)
	} else {
		if err := paths.WriteSecretFile(dictPath, []byte(defaultRedactionYAML)); err != nil {
			return err
		}
		fmt.Fprintf(out, "wrote %s (0600)\n", dictPath)
	}

	if !fileExists(paths.BindingsFile(home)) {
		if err := paths.WriteSecretFile(paths.BindingsFile(home), []byte(defaultBindingsYAML)); err != nil {
			return err
		}
		fmt.Fprintf(out, "wrote %s (0600)\n", paths.BindingsFile(home))
	}

	if err := trigger.Verify(); err != nil {
		return withCode(2, "embedded trigger skill: %v", err)
	}
	// Init deliberately installs nothing into a harness directory: it inventories
	// what is already there and writes its own home. Seeding ~/.claude/skills from a
	// command named "init" is a side effect the user did not ask for and cannot see.
	fmt.Fprintf(out, "thin trigger skill: run `collider trigger install` to place it in %s\n", triggerDir(cfg, skillsDir))

	problems := cfg.Validate()
	if config.HasErrors(problems) {
		for _, p := range problems {
			fmt.Fprintf(out, "  %s\n", p)
		}
		return withCode(2, "generated config has %d blocking problem(s)", countErrors(problems))
	}

	fmt.Fprintf(out, "\nNext: edit %s (gateways up front), then run `collider doctor`.\n", cfgPath)
	fmt.Fprintf(out, "Tip: subscribe external playbooks with `role: benchmark` first, then run `collider retro --upstream <name>` before adopting.\n")
	return nil
}

type symlinkInfo struct {
	name   string
	target string
}

// inventorySkills lists skill directory names and records symlinks instead of
// following them: writing through a managed symlink is what the design forbids.
func inventorySkills(dir string) ([]string, []symlinkInfo) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil
	}
	var skills []string
	var links []symlinkInfo
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(dir, name)
		info, statErr := os.Lstat(full)
		if statErr != nil {
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, readErr := os.Readlink(full)
			if readErr != nil {
				target = "(unreadable)"
			}
			links = append(links, symlinkInfo{name: name, target: target})
			continue
		}
		if info.IsDir() {
			skills = append(skills, name)
		}
	}
	sort.Strings(skills)
	sort.Slice(links, func(i, j int) bool { return links[i].name < links[j].name })
	return skills, links
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

const defaultRedactionYAML = `# L2 custom redaction dictionary (0600).
# Longest term wins. Every match is counted in the run's redaction stats.
#
# custom_terms:
#   "AcmePayCore": "<CLIENT_A>"
#   "internal-billing-api": "<SERVICE_A>"
# custom_regexes:
#   - name: employee_id
#     pattern: '\bEMP-\d{6}\b'
#     replacement: '<EMPLOYEE_ID>'
custom_terms: {}
custom_regexes: []
`

const defaultBindingsYAML = `# Upstream skill <-> canonical skill <-> Nowledge Mem skill binding table.
# ` + "`collider sync`" + ` fills base/lock entries; ` + "`collider adopt`" + ` registers hand-edited skills.
version: "1"
bindings: []
`
