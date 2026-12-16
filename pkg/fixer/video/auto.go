package video

import (
	"io"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

const (
	// activityLimit caps the motion of a single macroblock, in units of
	// motion. It is also what an intra coded one counts, since the encoder
	// found nothing like it in the reference pictures.
	activityLimit = 64 * motionUnit
	// activityRepair is the greatest motion, averaged over all rows of an I or
	// P picture with the intact ones counted as 0, with which its missing rows
	// are repaired.
	activityRepair = 8 * motionUnit
	// activityStill is the motion below which a wide gap of a B picture is
	// filled with unmoved copies.
	activityStill = 8 * motionUnit
	// wideGap is the share of the rows, as a divisor, from which on a B picture
	// counts as one with a wide gap.
	wideGap = 4
)

// The constants above were chosen by taking 3 to 60 of 68 rows out of intact
// pictures of three recorded broadcasts. A repaired P picture was called good
// if the pictures up to the next I picture had a mean squared error of up to
// 80, about where the damage begins to catch the eye. The rule tells good from
// bad in 83 % to 85 % of the cases, against 70 % for the limit of half of the
// rows the Slice and the MV fixer have. The error alone must not decide: it
// is smaller than that of a still picture even where the repaired rows are a
// mess of blocks. For I pictures, whose motion is only known from the picture
// before, it is right in 72 % to 79 % of the cases. A change of the scene right
// in front of the I picture goes unnoticed.

// Auto is a fixer that chooses for every damaged picture among the methods of
// the Freeze, the Slice and the MV fixer.
type Auto struct{}

// Ensure Auto implements the StreamFixer interface
var _ types.StreamFixer = (*Auto)(nil)

// NewAuto creates a new instance of Auto fixer.
func NewAuto() *Auto {
	return &Auto{}
}

// Type returns the type of the fixer.
func (f *Auto) Type() types.Type {
	return types.TypeVideo
}

// Name returns the name of the fixer.
func (f *Auto) Name() string {
	return "auto"
}

// Description returns the description of the fixer.
func (f *Auto) Description() string {
	return "Choose between freeze, slice and mv for every damaged picture, depending on how much of it is lost and how much the scene moves."
}

// Fix conceals the damage of the MPEG-2 video streams of the input with the
// method that fits it, picture by picture. The size of the gap and the motion
// vectors of the rows that are left decide:
//
//   - The missing rows of a P picture are replaced like the MV fixer does it
//     as long as little is lost or little moves. Otherwise the replaced rows
//     would be a mess of blocks that the following pictures build upon, and
//     the video stands still up to the next I picture like with the Freeze
//     fixer. In a still scene even a picture that lost most of its rows is
//     repaired; in a fast one, a picture that lost a quarter may not be.
//   - An I picture is treated the same way. As it has no motion vectors, those
//     of the P picture in front of it decide.
//   - The missing rows of a B picture are always replaced, as no other picture
//     depends on them: like the Slice fixer does it if the gap is wide and the
//     scene calm, where the motion at its edges says little about its middle,
//     and like the MV fixer does it otherwise.
//
// Damage that leaves no such choice (a picture without its headers or without a
// single intact row, a picture that was lost entirely) is concealed like the
// Freeze fixer does it.
func (f *Auto) Fix(input io.Reader) (output io.Reader, err error) {
	output = transform(input, f.strategy)
	return
}

// Select implements types.StreamFixer: it returns the handler for an MPEG-2
// video stream and nil for any other stream.
func (f *Auto) Select(program ts.Program, stream ts.Stream) (handler ts.Handler) {
	handler = selectVideo(stream, f.strategy)
	return
}

// strategy creates the strategy for one video stream.
func (f *Auto) strategy() (s strategy) {
	s = newFreezeStrategy(rowsChosen)
	return
}

// choose decides how the missing rows of pic are replaced. f is the motion of
// the picture itself or, if it is an I picture, of the P picture before it.
func (f *motionField) choose(pic *picture) (repair rowRepair) {
	missing, rows := int64(pic.missing), int64(len(pic.rows))
	activity, known := f.activity()
	repair = rowsMoved
	if pic.header.codingType == pictureTypeB {
		if known && activity < activityStill && missing*wideGap >= rows {
			repair = rowsCopied
		}
		return
	}
	if !known || activity*missing > activityRepair*rows {
		repair = rowsKept
	}
	return
}

// activity returns the mean motion of the macroblocks of the intact rows, in
// units of motion. known is false if there is no intact row.
func (f *motionField) activity() (mean int64, known bool) {
	count := int64(0)
	for i, intact := range f.pic.rows {
		if !intact {
			continue
		}
		for _, n := range f.row(i + 1) {
			motion := int64(activityLimit)
			if n.valid {
				motion = min(max(n.x, -n.x)+max(n.y, -n.y), activityLimit)
			}
			mean += motion
			count++
		}
	}
	if known = count > 0; known {
		mean /= count
	}
	return
}
