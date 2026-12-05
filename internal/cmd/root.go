package cmd

import (
	"errors"

	"github.com/spf13/cobra"
)

var rootCmd = &cobra.Command{
	Use:           "tsfixer <path>",
	Short:         "Error Concealment Tool for Transport Stream.",
	Args:          cobra.MinimumNArgs(0),
	RunE:          run,
	SilenceUsage:  true,
	SilenceErrors: true,
	Example:       "tsfixer input.ts",
}

func run(cmd *cobra.Command, args []string) (err error) {
	return errors.New("not implemented yet")
}

func Execute() error {
	rootCmd.Version = GetVersion()
	return rootCmd.Execute()
}
