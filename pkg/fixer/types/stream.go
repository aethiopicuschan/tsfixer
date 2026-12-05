package types

import (
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

// MaxFillTicks is the longest hole in the time line of an elementary stream
// that a fixer fills with generated access units, in 90 kHz ticks (10
// seconds). A longer hole is far more likely a change of the time base than
// a reception drop, so it is left open. The fixers of both media use this
// one limit, so that a drop is either filled in the video and in the audio
// or in neither of them.
//
// A fixer that leaves such a hole open and rewrites the packets around it
// calls ts.Emitter.MarkLoss, so that the loss stays visible to a
// demultiplexer although the continuity counters were renumbered.
const MaxFillTicks = 10 * 90000

// StreamFixer is a Fixer that conceals each elementary stream of its medium
// with a ts.Handler of its own. Fixers of this kind can share one pass over
// the transport stream (see fixer.Fix), which matters beyond speed: a fixer
// that runs behind another one no longer sees the packets the first one
// repaired as lost, and with them the hint that its own stream may have lost
// a multiple of 16 packets at the same time (ts.Unit.Suspects).
type StreamFixer interface {
	Fixer
	// Select returns the handler for an elementary stream the fixer takes
	// care of, or nil for any other stream. It has the contract of
	// ts.Config.Select: every call returns a new handler with its own state.
	Select(program ts.Program, stream ts.Stream) (handler ts.Handler)
}
