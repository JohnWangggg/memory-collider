// Package cli wires the collider command tree.
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/team"
)

// Version is the build version, overridable with -ldflags.
var Version = "0.5.12"

// NewRootCmd builds the root command with every v0.1 subcommand attached.
func NewRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "collider",
		Short:         "Memory Collider: collide your real friction traces with upstream skills",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       Version,
	}
	root.PersistentFlags().String("home", "", "Memory Collider home directory (default ~/.memory-collider)")
	root.AddCommand(newInitCmd(), newDoctorCmd(), newSyncCmd(), newCollideCmd(), newApplyCmd(), newHistoryCmd(), newRollbackCmd(), newAdoptCmd(), newMemCmd(), newStatusCmd(), newTriggerCmd(), newIgnoreCmd(), newEvalCmd(), newAuditCmd(), newExportCmd(), newOutcomeCmd(), newPatrolCmd(), newScheduleCmd(), newContributeCmd(), newTeamCmd(), newProjectsCmd(), newTrialCmd(), newUiCmd(), newMcpCmd())
	return root
}

// CancelOnInterrupt turns SIGINT/SIGTERM into a context cancellation instead of a
// dead process. A run that is mid-request must be allowed to stop between calls:
// killing it outright loses the Stage 1 checkpoint the design asks to keep.
func CancelOnInterrupt(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	return ctx, stop
}

// Execute runs the CLI and maps errors to an exit status.
func Execute() int {
	root := NewRootCmd()
	ctx, stop := CancelOnInterrupt(context.Background())
	defer stop()
	if err := root.ExecuteContext(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
		// errors.As, not a type assertion: a command that wraps an exit code in
		// a message must keep the code, or a scriptable failure reads as a crash.
		var coded *exitError
		if errors.As(err, &coded) {
			return coded.code
		}
		return 1
	}
	return 0
}

// exitError carries an explicit process exit code.
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

func withCode(code int, format string, args ...any) error {
	return &exitError{code: code, err: fmt.Errorf(format, args...)}
}

// resolveHome honours --home, then $MEMORY_COLLIDER_HOME, then ~/.memory-collider.
func resolveHome(cmd *cobra.Command) (string, error) {
	flag, err := cmd.Flags().GetString("home")
	if err != nil {
		return "", err
	}
	if flag != "" {
		abs, err := filepath.Abs(flag)
		if err != nil {
			return "", err
		}
		return abs, nil
	}
	return paths.Home()
}

// loadConfig reads and validates the config, reporting findings on stderr.
func loadConfig(cmd *cobra.Command) (*config.Config, string, error) {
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
	if err := checkTeam(cmd, cfg, home); err != nil {
		return nil, home, err
	}
	return cfg, home, nil
}

// checkTeam refuses to run while an enforced organization manifest disagrees with
// the working config. It lives in loadConfig, not in one command, so a new command
// cannot forget it and quietly read a rule set the team did not approve.
func checkTeam(cmd *cobra.Command, cfg *config.Config, home string) error {
	reasons := team.Verify(cfg, home)
	if len(reasons) == 0 {
		return nil
	}
	for _, reason := range reasons {
		fmt.Fprintf(cmd.ErrOrStderr(), "  %s\n", reason)
	}
	return withCode(2, "team enforcement: run `collider team pull` to accept %s", cfg.Team.Repository)
}

func countErrors(problems []config.Problem) int {
	n := 0
	for _, p := range problems {
		if p.Severity == config.SeverityError {
			n++
		}
	}
	return n
}
