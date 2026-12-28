package cli

import "github.com/spf13/cobra"

// newRootCmd builds the command tree. name is what help and errors call the
// program.
func newRootCmd(name string) *cobra.Command {
	return &cobra.Command{
		Use:     name,
		Short:   "Show which pull requests need your attention",
		Version: version(),
		// Without subcommands, cobra accepts any argument unless told not to.
		// Remove this line with the first subcommand: cobra then rejects
		// unknown commands itself and suggests close matches.
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
		// Run prints the error. Cobra would also print usage, and to stdout,
		// where a script reads the result.
		SilenceErrors: true,
		SilenceUsage:  true,
	}
}
