package video

import (
	"io"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

// Slice is a fixer that replaces the damaged macroblock rows of the video by
// a copy of the same rows of a reference picture.
type Slice struct{}

// Ensure Slice implements the Fixer interface
var _ types.StreamFixer = (*Slice)(nil)

// NewSlice creates a new instance of Slice fixer.
func NewSlice() *Slice {
	return &Slice{}
}

// Type returns the type of the fixer.
func (s *Slice) Type() types.Type {
	return types.TypeVideo
}

// Name returns the name of the fixer.
func (s *Slice) Name() string {
	return "slice"
}

// Description returns the description of the fixer.
func (s *Slice) Description() string {
	return "Replace only the damaged rows of a picture with copies from a reference picture, and conceal what cannot be repaired this way like freeze."
}

// Fix returns the input with every damaged picture of its MPEG-2 video
// streams made complete again: each macroblock row whose slices are
// missing or broken is replaced by a synthesized slice that copies the row
// from a reference picture, so the damage shrinks to a band that stands
// still. Later pictures still predict from the repaired rows, so the band
// may drift until the next I picture. An I picture cannot copy anything, so it
// becomes a P picture for this; its intact rows keep their content to the bit.
//
// Damage that cannot be repaired this way is concealed like the Freeze
// fixer does it, for the pictures up to the next intact I picture: a picture
// without its headers, an I or P picture that lost more than half of its rows
// (a band that large is no band any more), an I picture that ends a stretch
// concealed this way, and pictures that were lost entirely, which are filled
// in.
//
// A copied row repeats both fields of the reference frame, so in a moving
// scene the band shows two instants for the one picture it is in. What the
// Freeze fixer leaves alone is left alone here too: the pictures in front of
// the first intact I picture are only trimmed, a picture cut off by the end
// of the input and PES packets with scrambled packets are kept as they are,
// and input bytes outside the 188 byte packet grid are dropped.
func (s *Slice) Fix(input io.Reader) (output io.Reader, err error) {
	output = transform(input, s.strategy)
	return
}

// Select implements types.StreamFixer: it returns the handler for an MPEG-2
// video stream and nil for any other stream.
func (s *Slice) Select(program ts.Program, stream ts.Stream) (handler ts.Handler) {
	handler = selectVideo(stream, s.strategy)
	return
}

// strategy creates the strategy for one video stream.
func (s *Slice) strategy() (st strategy) {
	st = newFreezeStrategy(rowsCopied)
	return
}

// repairable reports whether the missing rows of a picture can be replaced
// by copy slices: it needs intact headers, a known sequence, and a reference
// picture to copy from, which an I picture does not have.
func repairable(pic *picture) (ok bool) {
	ok = pic.frame() && len(pic.rows) > 0 &&
		(pic.header.codingType == pictureTypeP || pic.header.codingType == pictureTypeB)
	return
}

// appendRepaired appends one picture of a unit to dst, made complete: its
// intact parts are copied and every row without intact slices gets a copy
// slice, or one that follows motion unless that is nil. The picture must be
// complete already or repairable.
func appendRepaired(dst []byte, a *assessment, pic *picture, motion *motionField) (payload []byte) {
	payload = dst
	source := a.unit.Payload
	// The headers, then the rows in order, then whatever follows the
	// slices (a sequence_end_code).
	for i := pic.first; i < pic.firstSlice; i++ {
		if p := &a.parts[i]; p.intact {
			payload = append(payload, source[p.start:p.end]...)
		}
	}
	for row := 1; row <= len(pic.rows); row++ {
		if !pic.rows[row-1] {
			payload = appendMissingRow(payload, pic, row, pic.header.codingType, pic.extension, motion)
			continue
		}
		for i := pic.firstSlice; i < pic.last; i++ {
			if p := &a.parts[i]; p.isSlice() && p.row() == row {
				payload = append(payload, source[p.start:p.end]...)
			}
		}
	}
	for i := pic.firstSlice; i < pic.last; i++ {
		if p := &a.parts[i]; p.intact && (!p.isSlice() || len(pic.rows) == 0) {
			payload = append(payload, source[p.start:p.end]...)
		}
	}
	return
}

// appendMissingRow appends a slice for a missing row of pic to dst: one that
// follows motion, or a copy slice if motion is nil or has none there. The
// picture it goes into has the given type and extension.
func appendMissingRow(dst []byte, pic *picture, row int, codingType uint8, extension pictureCodingExtension, motion *motionField) (payload []byte) {
	if motion != nil {
		if predictions, moved := motion.predict(row); moved {
			payload = appendPredictedSlice(dst, predictedSlice{
				row:                row,
				codingType:         codingType,
				fCode:              extension.fCode,
				framePredFrameDCT:  extension.framePredFrameDCT,
				quantiserScaleCode: pic.quantiserScaleCode,
				predictions:        predictions,
			})
			return
		}
	}
	payload = appendCopySlice(dst, copySlice{
		row:                row,
		mbWidth:            pic.sequence.mbWidth,
		codingType:         codingType,
		backward:           pic.backward,
		framePredFrameDCT:  extension.framePredFrameDCT,
		quantiserScaleCode: pic.quantiserScaleCode,
	})
	return
}
