package audio

import (
	"io"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

// Silence is a fixer that replaces damaged and lost audio frames by silent
// frames of the same configuration.
type Silence struct{}

// Ensure Silence implements the StreamFixer interface
var _ types.StreamFixer = (*Silence)(nil)

// NewSilence creates a new instance of Silence fixer.
func NewSilence() *Silence {
	return &Silence{}
}

// Type returns the type of the fixer.
func (s *Silence) Type() types.Type {
	return types.TypeAudio
}

// Name returns the name of the fixer.
func (s *Silence) Name() string {
	return "silence"
}

// Description returns the description of the fixer.
func (s *Silence) Description() string {
	return "Replace damaged and lost frames with silent frames, so that noise becomes a short silence."
}

// Fix returns the input with every damaged or lost frame of its ADTS audio
// streams replaced by a silent frame. The number of frames is restored from
// the time stamps, so the duration of the audio does not change. A stream
// without damage comes out byte for byte as it went in, with one exception:
// input bytes that belong to no transport packet (see package ts) are left
// out. Errors of the input surface when the output is read.
func (s *Silence) Fix(input io.Reader) (output io.Reader, err error) {
	output = conceal(input, methodSilence)
	return
}

// Select returns the handler that conceals stream if it is an ADTS audio
// stream, and nil for any other stream, so that the fixer can share one pass
// over the transport stream with a video fixer.
func (s *Silence) Select(program ts.Program, stream ts.Stream) (handler ts.Handler) {
	handler = selectStream(stream, methodSilence)
	return
}
