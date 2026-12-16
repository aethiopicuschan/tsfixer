package audio

import (
	"io"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

// Auto is a fixer that chooses for every hole in the audio among the methods
// of the Fade, the Repeat and the Silence fixer.
type Auto struct{}

// Ensure Auto implements the StreamFixer interface
var _ types.StreamFixer = (*Auto)(nil)

// NewAuto creates a new instance of Auto fixer.
func NewAuto() *Auto {
	return &Auto{}
}

// Type returns the type of the fixer.
func (a *Auto) Type() types.Type {
	return types.TypeAudio
}

// Name returns the name of the fixer.
func (a *Auto) Name() string {
	return "auto"
}

// Description returns the description of the fixer.
func (a *Auto) Description() string {
	return "Choose between fade, repeat and silence for every gap, depending on its length and the frames around it."
}

// Fix returns the input with the damage of its ADTS audio streams concealed
// by the method that fits it, hole by hole:
//
//   - If one of the frames next to the hole is fit for it, the hole is filled
//     like the Fade fixer does it. That is as close to the original as a
//     repeated frame where a single frame is missing, with less sound that
//     does not belong there, and much closer than silence everywhere else.
//   - If none is, a single missing frame is replaced by a copy of the frame in
//     front of it like the Repeat fixer does it. One frame is too short for
//     the reasons that forbid several copies to matter much.
//   - Everything else is replaced by silent frames like the Silence fixer
//     does it.
//
// Errors of the input surface when the output is read.
func (a *Auto) Fix(input io.Reader) (output io.Reader, err error) {
	output = conceal(input, methodAuto)
	return
}

// Select returns the handler that conceals stream if it is an ADTS audio
// stream, and nil for any other stream, so that the fixer can share one pass
// over the transport stream with a video fixer.
func (a *Auto) Select(program ts.Program, stream ts.Stream) (handler ts.Handler) {
	handler = selectStream(stream, methodAuto)
	return
}
