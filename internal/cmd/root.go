package cmd

import (
	"errors"
	"fmt"

	"github.com/aethiopicuschan/tsfixer/internal/update"
	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
	"github.com/spf13/cobra"
)

const flagList = "list"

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
	list, err := cmd.Flags().GetBool(flagList)
	if err != nil {
		return
	}
	if list {
		return printFixers(cmd.OutOrStdout())
	}
	// Show help when no input path is given.
	if len(args) == 0 {
		return cmd.Help()
	}
	return
}

func Execute() (err error) {
	// Set the version of the root command to the current version of the application.
	rootCmd.Version = GetVersion()

	// Check for updates and notify the user if a new version is available.
	isUpdateExist, latestVersion, err := update.Check(rootCmd.Version)
	if err != nil {
		if !errors.Is(err, tsferrors.ErrVersionIsDevel) {
			printWarn(rootCmd.OutOrStdout(), "Failed to check for updates")
		}
	} else {
		if isUpdateExist {
			printInfo(rootCmd.OutOrStdout(), fmt.Sprintf("A new version of tsfixer is available: %s (current: %s)", latestVersion, rootCmd.Version))
		}
	}
	err = nil

	// Execute the root command and return any errors that occur during execution.
	return rootCmd.Execute()
}

func init() {
	rootCmd.Flags().BoolP(flagList, "l", false, "List supported fixers and exit")
}
