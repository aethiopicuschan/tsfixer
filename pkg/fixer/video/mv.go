package video

import (
	"io"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

// MV is a fixer that replaces the damaged macroblock rows of the video by
// parts of a reference picture, moved like the rows around them.
type MV struct{}

// Ensure MV implements the Fixer interface
var _ types.StreamFixer = (*MV)(nil)

// NewMV creates a new instance of MV fixer.
func NewMV() *MV {
	return &MV{}
}

// Type returns the type of the fixer.
func (m *MV) Type() types.Type {
	return types.TypeVideo
}

// Name returns the name of the fixer.
func (m *MV) Name() string {
	return "mv"
}

// Description returns the description of the fixer.
func (m *MV) Description() string {
	return "Replace the damaged rows of a picture like slice, but let them follow the motion of the rows above and below."
}

// Fix does what the Slice fixer does, except for the content of the rows it
// replaces: instead of copying a macroblock from the same place of a reference
// picture, it predicts it with the motion vectors of one of the macroblocks
// next to it in the nearest intact rows above and below. That is the one
// whose motion agrees best with the others, so the damage is hidden in a
// pan or a scroll as well. No picture is decoded for this, only the syntax of
// the intact slices is read.
//
// An I picture has no motion vectors, so those of the P picture in front of it
// are used.
//
// A macroblock stands still like with the Slice fixer if its neighbours do,
// if their motion is so small or so uneven that it means nothing, or if there
// is none because they are lost or intra coded.
func (m *MV) Fix(input io.Reader) (output io.Reader, err error) {
	output = transform(input, m.strategy)
	return
}

// Select implements types.StreamFixer: it returns the handler for an MPEG-2
// video stream and nil for any other stream.
func (m *MV) Select(program ts.Program, stream ts.Stream) (handler ts.Handler) {
	handler = selectVideo(stream, m.strategy)
	return
}

// strategy creates the strategy for one video stream.
func (m *MV) strategy() (s strategy) {
	s = newFreezeStrategy(rowsMoved)
	return
}
