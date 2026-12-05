package fixer

import (
	"io"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

// Fix runs fixers over input and returns the repaired transport stream.
//
// The fixers that implement types.StreamFixer share a single pass over the
// stream: each elementary stream goes to the first of them that selects it.
// This is not the same as chaining their Fix methods. A loss usually hits
// all PIDs at once, and a loss of a multiple of 16 packets on one PID only
// shows through the losses seen on the others at that time. The first fixer
// of a chain repairs the continuity counters of its streams, so the second
// one would no longer see those hints and would leave such a loss alone.
//
// Fixers that do not implement types.StreamFixer are chained in front of
// that pass in the order given, so they still see the stream as recorded.
// With no fixers the input is returned as it is.
func Fix(input io.Reader, fixers ...types.Fixer) (output io.Reader, err error) {
	output = input
	var streams []types.StreamFixer
	for _, f := range fixers {
		if s, ok := f.(types.StreamFixer); ok {
			streams = append(streams, s)
			continue
		}
		if output, err = f.Fix(output); err != nil {
			output = nil
			return
		}
	}
	switch len(streams) {
	case 0:
	case 1:
		if output, err = streams[0].Fix(output); err != nil {
			output = nil
		}
	default:
		output = ts.NewTransformer(output, ts.Config{
			Select: func(program ts.Program, stream ts.Stream) (handler ts.Handler) {
				for _, s := range streams {
					if handler = s.Select(program, stream); handler != nil {
						return
					}
				}
				return
			},
		})
	}
	return
}
