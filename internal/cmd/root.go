package cmd

import (
	"errors"
	"fmt"
	"os"

	"github.com/aethiopicuschan/tsfixer/internal/update"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
	"github.com/spf13/cobra"
)

const (
	flagList    = "list"
	flagNoColor = "no-color"
	flagAudio   = "audio"
	flagVideo   = "video"

	// defaultFixerName is the name of the fixer used when no fixer is specified.
	defaultFixerName = "none"
)

var rootCmd = &cobra.Command{
	Use:           "tsfixer <input ts path> <output ts path> --audio <fixer name> --video <fixer name>",
	Short:         "Error Concealment Tool for Transport Stream.",
	Args:          cobra.MinimumNArgs(0),
	RunE:          run,
	SilenceUsage:  true,
	SilenceErrors: true,
	Example:       "tsfixer  input.ts output.ts --video freeze --audio silence",
	// The flags are already written in Use, so do not append "[flags]" to the usage line.
	DisableFlagsInUseLine: true,
}

func run(cmd *cobra.Command, args []string) (err error) {
	list, err := cmd.Flags().GetBool(flagList)
	if err != nil {
		return
	}
	if list {
		return printFixers(cmd.OutOrStdout())
	}
	// Make sure that the specified fixers are supported.
	for _, target := range []struct {
		flag string
		t    types.Type
	}{
		{flag: flagVideo, t: types.TypeVideo},
		{flag: flagAudio, t: types.TypeAudio},
	} {
		var name string
		if name, err = cmd.Flags().GetString(target.flag); err != nil {
			return
		}
		if ok, _ := fixer.GetFixer(target.t, name); !ok {
			err = tsferrors.ErrUnsupportedFixer
			return
		}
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

	// Parse the flags in advance, because the messages below are written before the root command is executed.
	// Errors are ignored here, since they are reported when the root command is executed.
	if err = rootCmd.ParseFlags(os.Args[1:]); err == nil {
		colorDisabled, _ = rootCmd.Flags().GetBool(flagNoColor)
	}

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

	// Execute the root command and report any errors that occur during execution.
	if err = rootCmd.Execute(); err != nil {
		printError(rootCmd.ErrOrStderr(), err.Error())
	}
	return
}

func init() {
	rootCmd.Flags().BoolP(flagList, "l", false, "List supported fixers and exit")
	rootCmd.Flags().Bool(flagNoColor, false, "Disable colored output")
	rootCmd.Flags().String(flagAudio, defaultFixerName, "Name of the fixer for audio")
	rootCmd.Flags().String(flagVideo, defaultFixerName, "Name of the fixer for video")
}
