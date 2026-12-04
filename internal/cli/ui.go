package cli

import (
	"github.com/johnwangggg/memory-collider/internal/appui"

	"github.com/spf13/cobra"
)

// newUiCmd opens the native window over the evidence the patrols and audits
// have accumulated. The evidence ledgers stay read-only; the window writes
// only its own appearance preference inside the selected home.
func newUiCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "ui",
		Short: "Open the native desktop window (read-only evidence view)",
		RunE: func(cmd *cobra.Command, args []string) error {
			home, err := resolveHome(cmd)
			if err != nil {
				return err
			}
			return appui.Run(home)
		},
	}
}
