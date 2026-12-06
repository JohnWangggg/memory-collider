package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/trigger"
)

func newTriggerCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "trigger",
		Short: "Install or inspect the thin trigger skill that launches one collision run",
		Long: `The thin trigger is the only Memory Collider file a host agent loads. It runs
` + "`collider collide --session <this session>`" + ` once and hands the review back to the
human, because an agent reviewing its own proposal is 球员兼裁判.

It is installed on request, never as a side effect of ` + "`collider init`" + `: writing into
~/.claude/skills from an inventory command is a surprise the user cannot see.`,
	}
	cmd.AddCommand(newTriggerStatusCmd(), newTriggerInstallCmd())
	return cmd
}

func newTriggerStatusCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Report whether the thin trigger skill is installed and current",
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, _ := cmd.Flags().GetString("dir")
			if dir == "" {
				cfg, _, err := loadConfig(cmd)
				if err != nil {
					return err
				}
				dir = triggerDir(cfg, "")
			}
			if dir == "" {
				return withCode(2, "no claude_code target is configured; pass --dir to choose one")
			}
			installed, current := trigger.Installed(dir)
			out := cmd.OutOrStdout()
			switch {
			case !installed:
				fmt.Fprintf(out, "missing: %s\nInstall it with: collider trigger install\n", trigger.Path(dir))
			case current:
				fmt.Fprintf(out, "current: %s\n", trigger.Path(dir))
			default:
				fmt.Fprintf(out, "stale: %s (edited by hand or from an older release)\nInstall it with: collider trigger install --force\n", trigger.Path(dir))
			}
			return nil
		},
	}
	cmd.Flags().String("dir", "", "Agent Skills directory to inspect (default: the configured claude_code target)")
	return cmd
}

func newTriggerInstallCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Write the thin trigger skill into an Agent Skills directory",
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, _ := cmd.Flags().GetString("dir")
			if dir == "" {
				cfg, _, err := loadConfig(cmd)
				if err != nil {
					return err
				}
				dir = triggerDir(cfg, "")
			}
			if dir == "" {
				return withCode(2, "no claude_code target is configured; pass --dir to choose one")
			}
			if err := trigger.Verify(); err != nil {
				return withCode(2, "embedded trigger skill is invalid: %v", err)
			}
			force, _ := cmd.Flags().GetBool("force")
			path, wrote, err := trigger.Install(config.ExpandPath(dir), force)
			if errors.Is(err, trigger.ErrStale) {
				return withCode(2, "%s already exists and differs from this release; re-run with --force to replace it (any hand edit in it will be lost)", path)
			}
			if err != nil {
				return withCode(2, "%v", err)
			}
			out := cmd.OutOrStdout()
			if wrote {
				fmt.Fprintf(out, "wrote %s (0600)\n", path)
			} else {
				fmt.Fprintf(out, "already current: %s\n", path)
			}
			fmt.Fprintln(out, "From a host agent: let it run `collider collide --session <this session>`, then review in the terminal.")
			return nil
		},
	}
	cmd.Flags().String("dir", "", "Agent Skills directory to install into (default: the configured claude_code target)")
	cmd.Flags().Bool("force", false, "replace an existing trigger skill that was edited by hand or written by an older release")
	return cmd
}

// triggerDir resolves the Agent Skills directory the trigger belongs in: the first
// enabled claude_code target, which is where the host agent reads its skills.
func triggerDir(cfg *config.Config, fallback string) string {
	for _, target := range activeTargets(cfg) {
		if target.Type == "claude_code" && target.Path != "" {
			return target.Resolved().Path
		}
	}
	return fallback
}
