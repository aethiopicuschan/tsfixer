package audio

import (
	"io"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
)

// None is a fixer that does not modify the input audio.
type None struct{}

// Ensure None implements the Fixer interface
var _ types.Fixer = (*None)(nil)

// New creates a new instance of None fixer.
func NewNone() *None {
	return &None{}
}

// Type returns the type of the fixer.
func (n *None) Type() types.Type {
	return types.TypeAudio
}

// Name returns the name of the fixer.
func (n *None) Name() string {
	return "none"
}

// Description returns the description of the fixer.
func (n *None) Description() string {
	return "Do not conceal the audio."
}

// Fix returns the input audio without any modifications.
func (n *None) Fix(input io.Reader) (output io.Reader, err error) {
	output = input
	return
}
