package cmd

import (
	"errors"
	"fmt"
	"io"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

// printFixers writes the names of the supported fixers to w, grouped by type.
func printFixers(w io.Writer) (err error) {
	fixers := fixer.GetFixer()
	if _, err = fmt.Fprintf(w, "List of supported fixers:\n\n"); err != nil {
		err = errors.Join(err, tsferrors.ErrFailedToWrite)
		return
	}
	for _, t := range []types.Type{types.TypeVideo, types.TypeAudio} {
		if _, err = fmt.Fprintf(w, "%s:\n", t); err != nil {
			err = errors.Join(err, tsferrors.ErrFailedToWrite)
			return
		}
		for _, f := range fixers {
			if f.Type() != t {
				continue
			}
			if _, err = fmt.Fprintf(w, "  %s\n", f.Name()); err != nil {
				err = errors.Join(err, tsferrors.ErrFailedToWrite)
				return
			}
		}
	}
	return
}
