package cmd

import (
	"errors"
	"fmt"
	"io"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

// printFixers writes the names and the descriptions of the supported fixers to w, grouped by type.
func printFixers(w io.Writer) (err error) {
	fixers := fixer.GetFixers()
	// Align the descriptions behind the longest name.
	width := 0
	for _, f := range fixers {
		width = max(width, len(f.Name()))
	}
	if _, err = fmt.Fprintf(w, "List of supported fixers:\n"); err != nil {
		err = errors.Join(err, tsferrors.ErrFailedToWrite)
		return
	}
	for _, t := range []types.Type{types.TypeVideo, types.TypeAudio} {
		if _, err = fmt.Fprintf(w, "\n%s:\n", t); err != nil {
			err = errors.Join(err, tsferrors.ErrFailedToWrite)
			return
		}
		for _, f := range fixers {
			if f.Type() != t {
				continue
			}
			if _, err = fmt.Fprintf(w, "  %-*s  %s\n", width, f.Name(), f.Description()); err != nil {
				err = errors.Join(err, tsferrors.ErrFailedToWrite)
				return
			}
		}
	}
	return
}

// printInfo writes an informational message to w.
// The label is highlighted when w is a terminal that supports colors.
func printInfo(w io.Writer, msg string) (err error) {
	return printLabeled(w, "Info:", ansiBoldCyan, msg)
}

// printWarn writes a warning message to w.
// The label is highlighted when w is a terminal that supports colors.
func printWarn(w io.Writer, msg string) (err error) {
	return printLabeled(w, "Warning:", ansiBoldYellow, msg)
}

// printError writes an error message to w.
// The label is highlighted when w is a terminal that supports colors.
func printError(w io.Writer, msg string) (err error) {
	return printLabeled(w, "Error:", ansiBoldRed, msg)
}

// printLabeled writes msg to w with a label in front of it.
// The label is highlighted with the color escape sequence when w is a terminal that supports colors.
func printLabeled(w io.Writer, label, color, msg string) (err error) {
	if supportsColor(w) {
		label = color + label + ansiReset
	}
	if _, err = fmt.Fprintf(w, "%s %s\n", label, msg); err != nil {
		err = errors.Join(err, tsferrors.ErrFailedToWrite)
		return
	}
	return
}
