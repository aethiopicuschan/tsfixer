package audio

import (
	"io"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

// Repeat is a fixer that replaces a single lost audio frame by a copy of the
// frame in front of it, and behaves like Silence in every other case.
type Repeat struct{}

// Ensure Repeat implements the StreamFixer interface
var _ types.StreamFixer = (*Repeat)(nil)

// NewRepeat creates a new instance of Repeat fixer.
func NewRepeat() *Repeat {
	return &Repeat{}
}

// Type returns the type of the fixer.
func (r *Repeat) Type() types.Type {
	return types.TypeAudio
}

// Name returns the name of the fixer.
func (r *Repeat) Name() string {
	return "repeat"
}

// Description returns the description of the fixer.
func (r *Repeat) Description() string {
	return "Repeat the previous frame for a single lost frame, and conceal longer losses like silence."
}

// Fix returns the input with the damage of its ADTS audio streams concealed.
// Where exactly one frame is missing between two intact frames, the frame in
// front of it is repeated; every other damaged or lost frame is replaced by
// a silent frame as Silence does, and the same holds for a stream without
// damage. Errors of the input surface when the output is read.
func (r *Repeat) Fix(input io.Reader) (output io.Reader, err error) {
	output = conceal(input, methodRepeat)
	return
}

// Select returns the handler that conceals stream if it is an ADTS audio
// stream, and nil for any other stream, so that the fixer can share one pass
// over the transport stream with a video fixer.
func (r *Repeat) Select(program ts.Program, stream ts.Stream) (handler ts.Handler) {
	handler = selectStream(stream, methodRepeat)
	return
}
