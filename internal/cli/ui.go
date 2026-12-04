package cli

import (
	"github.com/johnwangggg/memory-collider/internal/appui"

	"github.com/spf13/cobra"
)

// newUiCmd opens the native window: a read-only view over the evidence the
// patrols and audits have accumulated. It writes nothing; the ledgers stay
// owned by the CLI commands exactly as before.
func newUiCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "ui",
		Short: "Open the native desktop window (read-only evidence view)",
		RunE: func(cmd *cobra.Command, args []string) error {
			return appui.Run()
		},
	}
}
