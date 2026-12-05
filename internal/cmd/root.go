package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/aethiopicuschan/tsfixer/internal/update"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/fs"
	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
	"github.com/spf13/cobra"
)

const (
	flagList      = "list"
	flagNoColor   = "no-color"
	flagAudio     = "audio"
	flagVideo     = "video"
	flagInput     = "input"
	flagOutput    = "output"
	flagOverwrite = "overwrite"

	// defaultFixerName is the name of the fixer used when no fixer is specified.
	defaultFixerName = "none"
)

var rootCmd = &cobra.Command{
	Use:           "tsfixer --input <input ts path> --output <output ts path> --audio <audio fixer name> --video <video fixer name>",
	Short:         "Error Concealment Tool for Transport Stream.",
	Args:          cobra.MinimumNArgs(0),
	RunE:          run,
	SilenceUsage:  true,
	SilenceErrors: true,
	Example:       "tsfixer --input input.ts --output output.ts --video freeze --audio silence",
	// The flags are already written in Use, so do not append "[flags]" to the usage line.
	DisableFlagsInUseLine: true,
}

func run(cmd *cobra.Command, args []string) (err error) {
	// List
	list, err := cmd.Flags().GetBool(flagList)
	if err != nil {
		return
	}
	if list {
		return printFixers(cmd.OutOrStdout())
	}

	// Input and output paths
	inputPath, err := cmd.Flags().GetString(flagInput)
	if err != nil {
		return
	}
	exist := fs.IsExist(inputPath)
	if !exist {
		err = tsferrors.ErrInputFileNotFound
		return
	}
	outputPath, err := cmd.Flags().GetString(flagOutput)
	if err != nil {
		return
	}
	if inputPath == outputPath || fs.IsSameFile(inputPath, outputPath) {
		err = tsferrors.ErrSameIO
		return
	}
	overwrite, err := cmd.Flags().GetBool(flagOverwrite)
	if err != nil {
		return
	}
	// An existing output file is replaced only after the fix succeeded, so it is not removed here.
	if fs.IsExist(outputPath) && !overwrite {
		err = tsferrors.ErrOutputFileAlreadyExists
		return
	}

	// Fix
	ok, videoFixer := fixer.GetFixer(types.TypeVideo, defaultFixerName)
	if !ok {
		err = tsferrors.ErrUnsupportedFixer
		return
	}
	ok, audioFixer := fixer.GetFixer(types.TypeAudio, defaultFixerName)
	if !ok {
		err = tsferrors.ErrUnsupportedFixer
		return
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
		if ok, fixer := fixer.GetFixer(target.t, name); !ok {
			err = tsferrors.ErrUnsupportedFixer
			return
		} else {
			switch target.t {
			case types.TypeVideo:
				videoFixer = fixer
			case types.TypeAudio:
				audioFixer = fixer
			}
		}
	}

	// Show tool name with version
	printInfo(cmd.OutOrStdout(), fmt.Sprintf("tsfixer version %s", GetVersion()))

	// Show the selected fixers for video and audio.
	printInfo(cmd.OutOrStdout(), fmt.Sprintf("Selected video fixer: %s", videoFixer.Name()))
	printInfo(cmd.OutOrStdout(), fmt.Sprintf("Selected audio fixer: %s", audioFixer.Name()))

	// Fix the input file and write the result to the output file.
	start := time.Now()
	bar := newProgress(cmd.OutOrStdout())
	written, err := fixFile(cmd.Context(), fixParams{
		InputPath:  inputPath,
		OutputPath: outputPath,
		Fixers:     []types.Fixer{videoFixer, audioFixer},
		OnProgress: bar.update,
		FreeSpace:  fs.FreeSpace,
	})
	bar.finish()
	if err != nil {
		return
	}
	printInfo(cmd.OutOrStdout(), fmt.Sprintf("Wrote %s to %s in %s", formatBytes(written), outputPath, time.Since(start).Round(time.Millisecond)))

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

	// Stop gracefully on Ctrl+C or a termination request, so that temporary files are removed.
	// Once the first signal arrived, the default behavior is restored, so that a second one exits at once.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		stop()
	}()

	// Execute the root command and report any errors that occur during execution.
	if err = rootCmd.ExecuteContext(ctx); err != nil {
		printError(rootCmd.ErrOrStderr(), err.Error())
	}
	return
}

func init() {
	rootCmd.Flags().BoolP(flagList, "l", false, "List supported fixers and exit")
	rootCmd.Flags().Bool(flagNoColor, false, "Disable colored output")
	rootCmd.Flags().StringP(flagInput, "i", "", "Path to the input TS file")
	rootCmd.Flags().StringP(flagOutput, "o", "", "Path to the output TS file")
	rootCmd.Flags().String(flagAudio, defaultFixerName, "Name of the fixer for audio")
	rootCmd.Flags().String(flagVideo, defaultFixerName, "Name of the fixer for video")
	rootCmd.Flags().BoolP(flagOverwrite, "w", false, "Overwrite the output file if it already exists")
}
