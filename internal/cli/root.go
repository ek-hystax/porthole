package cli

import "github.com/spf13/cobra"

// newRootCmd builds the command tree. name is what help and errors call the
// program.
func newRootCmd(app *App, name string) *cobra.Command {
	root := &cobra.Command{
		Use:     name,
		Short:   "Show which pull requests need your attention",
		Version: version(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
		// Run prints the error. Cobra would also print usage, and to stdout,
		// where a script reads the result.
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.PersistentFlags().StringP(profileFlag, "p", "", "use the profile `NAME` instead of the one for this checkout")
	root.AddCommand(newTodoCmd(app), newMineCmd(app), newTrackCmd(app), newPrdCmd(app), newStaleBranchesCmd(app), newProfileCmd(app))
	return root
}
