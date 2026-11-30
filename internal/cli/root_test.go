package cli

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// A command that wraps an exit code in a message must keep the code: scripts
// branch on 2 (refused) versus 1 (failed), and a lost code reads as a crash.
func TestAWrappedExitCodeKeepsItsCode(t *testing.T) {
	wrapped := fmt.Errorf("apply: %w", withCode(2, "two targets refused"))

	var coded *exitError
	if !errors.As(wrapped, &coded) {
		t.Fatalf("errors.As found no exit code in %v", wrapped)
	}
	if coded.code != 2 {
		t.Fatalf("code = %d, want 2", coded.code)
	}
	if !strings.Contains(wrapped.Error(), "two targets refused") {
		t.Fatalf("the message was lost: %v", wrapped)
	}
}

// Every command builds on the same root, so a root that errors on a clean run
// would make `collider --help` look like a failure.
func TestASuccessfulCommandIsNotAnError(t *testing.T) {
	root := NewRootCmd()
	root.AddCommand(&cobra.Command{
		Use:  "quiet",
		RunE: func(cmd *cobra.Command, args []string) error { return nil },
	})
	root.SetArgs([]string{"quiet"})

	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	if err := root.Execute(); err != nil {
		t.Fatalf("Execute: %v", err)
	}
}
