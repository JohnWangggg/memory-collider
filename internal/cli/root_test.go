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

// Five commands end a run with a notice and exit 0 so a scheduler does not page:
// "nothing new", "nothing to audit after privacy withholding", "no thread belongs
// to <project>". Printing ERROR: for those told a reader the opposite of what the
// exit status says, and a wrapper that greps stderr for ERROR would page on a
// quiet week.
func TestAZeroExitCodeIsANoticeNotAnError(t *testing.T) {
	cases := []struct {
		name  string
		err   error
		code  int
		label string
	}{
		{"clean run", nil, 0, ""},
		{"quiet outcome", withCode(0, "nothing new: every candidate thread is already consumed"), 0, "NOTE:"},
		{"refusal", withCode(2, "two targets refused"), 2, "ERROR:"},
		{"plain failure", errors.New("gateway exploded"), 1, "ERROR:"},
		{"wrapped quiet outcome", fmt.Errorf("patrol: %w", withCode(0, "nothing to audit")), 0, "NOTE:"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			code := exitStatus(&out, tc.err)
			if code != tc.code {
				t.Fatalf("exit = %d, want %d (stderr %q)", code, tc.code, out.String())
			}
			switch {
			case tc.label == "" && out.Len() != 0:
				t.Fatalf("a clean run must print nothing, got %q", out.String())
			case tc.label == "NOTE:":
				if !strings.Contains(out.String(), "NOTE:") || strings.Contains(out.String(), "ERROR:") {
					t.Fatalf("a zero exit code must read as a notice: %q", out.String())
				}
			case tc.label == "ERROR:":
				if !strings.Contains(out.String(), "ERROR:") {
					t.Fatalf("a failure must read as an error: %q", out.String())
				}
			}
		})
	}
}
