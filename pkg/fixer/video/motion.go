package video

import (
	"github.com/aethiopicuschan/m2vsyntax"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

const (
	// motionRadius is the number of columns to either side of a lost
	// macroblock whose neighbours in the intact rows are asked for their motion.
	motionRadius = 2
	// motionUnit is the number of units of motion in half a sample.
	motionUnit = 16
	// motionLimit caps the distance between two motions, so that a few
	// neighbours that move in an entirely different way do not outweigh the
	// others.
	motionLimit = 16 * motionUnit
	// motionBias is how much nearer to its neighbours, on average, a motion has
	// to be than standing still is. Still scenes are coded with small
	// vectors that mean nothing, and an unmoved copy is perfect there. This is
	// the value for a neighbour one row away. It grows by half of it with
	// every further row, as the motion there tells less about the gap.
	motionBias = motionUnit * 4 / 5
	// motionWeight is the weight of a neighbour one row away. It is divided
	// by the distance for rows further away.
	motionWeight = 1 << 16
)

// motionColumnWeights are the weights, in percent, of the neighbours by the
// number of columns they are away.
var motionColumnWeights = [motionRadius + 1]int64{100, 60, 36}

// The constants above were chosen by taking rows out of intact pictures of
// recorded broadcasts and comparing the decoded result with the original. The
// result depends little on any of them.

// neighbour is an intact macroblock next to a gap: its prediction, and the
// motion it stands for.
type neighbour struct {
	prediction
	// valid is false for macroblocks that tell no motion, the intra coded ones.
	valid bool
	// x and y are the motion over the distance between two reference pictures,
	// in units of motion and lines of the frame. They make vectors of
	// different directions and types comparable.
	x, y int64
	// weight is how much the neighbour counts.
	weight int64
	// bias is the advantage standing still gets on its account.
	bias int64
}

// references holds the distances of a picture to the reference pictures
// shown before and after it, in any unit.
type references [2]int64

// referencesOf returns the distances of a picture that is shown at pts from
// the two reference pictures of the decoder. They only matter for B pictures,
// and are taken as equal if they are not known.
func (s *freezeStrategy) referencesOf(pts ts.Timestamp) (distances references) {
	distances = references{1, 1}
	if s.anchors < 2 {
		return
	}
	if before, after := pts.Sub(s.forward), s.backward.Sub(pts); before > 0 && after > 0 {
		distances = references{before, after}
	}
	return
}

// motionField gives the predictions for the missing rows of a picture. It
// derives them from the motion vectors of the intact rows next to the gap.
type motionField struct {
	a         *assessment
	pic       *picture
	distances references
	// rows holds the rows read so far.
	rows map[int][]neighbour
}

// newMotionField creates the motionField of a repairable picture.
func newMotionField(a *assessment, pic *picture, distances references) (f *motionField) {
	f = &motionField{a: a, pic: pic, distances: distances, rows: map[int][]neighbour{}}
	return
}

// still returns the prediction the Slice fixer uses: an unmoved copy of the
// nearer reference picture.
func (f *motionField) still() (p prediction) {
	p.directions[m2vsyntax.Forward] = !f.backward()
	p.directions[m2vsyntax.Backward] = f.backward()
	return
}

// backward reports whether an unmoved copy is taken from the reference
// picture that is shown after the picture.
func (f *motionField) backward() (ok bool) {
	ok = f.pic.header.codingType == pictureTypeB && f.pic.backward
	return
}

// predict returns the predictions of the macroblocks of a row. They come from
// the nearest intact rows above and below it, or from the row itself if it is
// intact, which is the case if they are for another picture. moved is false if
// all of them are unmoved copies.
func (f *motionField) predict(row int) (predictions []prediction, moved bool) {
	above, below := row, row
	for above >= 1 && !f.pic.rows[above-1] {
		above--
	}
	for below <= len(f.pic.rows) && !f.pic.rows[below-1] {
		below++
	}
	still := f.still()
	width := f.pic.sequence.mbWidth
	predictions = make([]prediction, width)
	var near []neighbour
	for column := range predictions {
		near = f.collect(near[:0], above, max(row-above, 1), column)
		if below > above {
			near = f.collect(near, below, below-row, column)
		}
		p := still
		if best := mostCommon(near); best != nil {
			p = best.prediction
			p.fit(column, row, width, len(f.pic.rows))
			moved = moved || p != still
		}
		predictions[column] = p
	}
	return
}

// collect appends the neighbours of a column in an intact row to near, with
// their weights. The row is distance rows away; there may be no such row.
func (f *motionField) collect(near []neighbour, row int, distance int, column int) (out []neighbour) {
	out = near
	if row < 1 || row > len(f.pic.rows) {
		return
	}
	neighbours := f.row(row)
	for offset := -motionRadius; offset <= motionRadius; offset++ {
		if i := column + offset; i >= 0 && i < len(neighbours) && neighbours[i].valid {
			n := neighbours[i]
			n.weight = motionWeight * motionColumnWeights[max(offset, -offset)] / int64(distance)
			n.bias = n.weight * motionBias * int64(distance+1) / 2
			out = append(out, n)
		}
	}
	return
}

// row returns the macroblocks of an intact row.
func (f *motionField) row(row int) (neighbours []neighbour) {
	neighbours, ok := f.rows[row]
	if ok {
		return
	}
	neighbours = make([]neighbour, f.pic.sequence.mbWidth)
	var slice m2vsyntax.Slice
	for i := f.pic.firstSlice; i < f.pic.last; i++ {
		p := &f.a.parts[i]
		if !p.isSlice() || p.row() != row || slice.Parse(p.data(f.a.unit.Payload), f.pic.syntax) != nil {
			continue
		}
		for j := range slice.Macroblocks {
			mb := &slice.Macroblocks[j]
			neighbours[mb.Column] = f.neighbour(mb)
		}
	}
	f.rows[row] = neighbours
	return
}

// neighbour converts a macroblock of an intact row.
func (f *motionField) neighbour(mb *m2vsyntax.Macroblock) (n neighbour) {
	if mb.Intra {
		return
	}
	n.valid = true
	n.directions = [2]bool{mb.MotionForward, mb.MotionBackward}
	n.vectors = mb.Vectors
	n.selects = mb.FieldSelect
	switch mb.Prediction {
	case m2vsyntax.FieldPrediction:
		n.field = true
	case m2vsyntax.DualPrime:
		// Without its second half, which averages the fields of opposite
		// parity, it is a field prediction from the fields of the same
		// parity.
		n.field = true
		n.vectors[1] = n.vectors[0]
		n.selects[1][m2vsyntax.Forward] = 1
	}
	count := int64(0)
	for direction, used := range n.directions {
		if !used {
			continue
		}
		first, second := n.vectors[0][direction], n.vectors[1][direction]
		x, y := int64(first.X)*motionUnit, int64(first.Y)*motionUnit
		if n.field {
			// The mean of both vectors. Their lines are twice as far apart.
			x = (x + int64(second.X)*motionUnit) / 2
			y += int64(second.Y) * motionUnit
		}
		if f.pic.header.codingType == pictureTypeB {
			distance := f.distances[direction]
			if direction == m2vsyntax.Backward {
				distance = -distance
			}
			total := f.distances[0] + f.distances[1]
			x, y = x*total/distance, y*total/distance
		}
		n.x += x
		n.y += y
		count++
	}
	n.x /= count
	n.y /= count
	return
}

// mostCommon returns the neighbour whose motion is nearest to those of all
// the others, or nil if standing still is about as near. It is the median of
// the vectors, so it ignores the odd one out, and unlike a mean it is a motion
// that does occur.
func mostCommon(near []neighbour) (best *neighbour) {
	cost := func(x int64, y int64) (sum int64) {
		for i := range near {
			n := &near[i]
			sum += n.weight * min(max(n.x-x, x-n.x)+max(n.y-y, y-n.y), motionLimit)
		}
		return
	}
	least := cost(0, 0)
	for i := range near {
		least -= near[i].bias
	}
	for i := range near {
		if c := cost(near[i].x, near[i].y); c < least {
			least, best = c, &near[i]
		}
	}
	return
}
