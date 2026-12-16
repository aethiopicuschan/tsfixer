package audio

import (
	"io"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

// Fade is a fixer that conceals like Silence and in addition fades the sound
// out in front of a silence and in again behind it.
type Fade struct{}

// Ensure Fade implements the StreamFixer interface
var _ types.StreamFixer = (*Fade)(nil)

// NewFade creates a new instance of Fade fixer.
func NewFade() *Fade {
	return &Fade{}
}

// Type returns the type of the fixer.
func (f *Fade) Type() types.Type {
	return types.TypeAudio
}

// Name returns the name of the fixer.
func (f *Fade) Name() string {
	return "fade"
}

// Description returns the description of the fixer.
func (f *Fade) Description() string {
	return "Conceal like silence, and fade the sound out before and in after it by changing the volume of intact frames."
}

// Fix returns the input with every damaged or lost frame of its ADTS audio
// streams replaced by a silent frame as Silence does. The intact frames next
// to a silence are changed as well: their global_gain is lowered, the more
// the closer they are to it, without encoding anything anew. A frame whose
// syntax is not understood keeps its volume, and the same holds for a stream
// without damage as for Silence. Errors of the input surface when the output
// is read.
func (f *Fade) Fix(input io.Reader) (output io.Reader, err error) {
	output = conceal(input, methodFade)
	return
}

// Select returns the handler that conceals stream if it is an ADTS audio
// stream, and nil for any other stream, so that the fixer can share one pass
// over the transport stream with a video fixer.
func (f *Fade) Select(program ts.Program, stream ts.Stream) (handler ts.Handler) {
	handler = selectStream(stream, methodFade)
	return
}
