package video

import (
	"io"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

// Trim is a fixer that removes the damaged data of the video and leaves the
// concealment to the decoder.
type Trim struct{}

// Ensure Trim implements the Fixer interface
var _ types.StreamFixer = (*Trim)(nil)

// NewTrim creates a new instance of Trim fixer.
func NewTrim() *Trim {
	return &Trim{}
}

// Type returns the type of the fixer.
func (t *Trim) Type() types.Type {
	return types.TypeVideo
}

// Name returns the name of the fixer.
func (t *Trim) Name() string {
	return "trim"
}

// Description returns the description of the fixer.
func (t *Trim) Description() string {
	return "Remove only the damaged data and leave the concealment to the decoder. Lost pictures are not filled in."
}

// Fix returns the input with the broken parts of every MPEG-2 video stream
// removed: the slice that runs into a loss, the bytes behind a loss up to
// the next start code, and the slices of pictures whose headers are lost.
// What remains of a picture are complete slices only, so a decoder sees
// which rows are missing and can conceal them by its own means. Nothing is
// synthesized and lost pictures are not filled in, so the number of pictures
// stays what it is in the input.
//
// A picture that is cut off by the end of the input is kept as it is, and
// so are PES packets with packets that are still scrambled. Running the
// fixer over its own output changes nothing: zero stuffing marks where it
// removed rows, which tells them from rows that a loss without a gap joined.
// Output of versions that did not write these marks can lose the row in
// front of a removed band when it passes again. Input bytes outside the 188
// byte packet grid are dropped, see ts.NewTransformer.
func (t *Trim) Fix(input io.Reader) (output io.Reader, err error) {
	output = transform(input, t.strategy)
	return
}

// Select implements types.StreamFixer: it returns the handler for an MPEG-2
// video stream and nil for any other stream.
func (t *Trim) Select(program ts.Program, stream ts.Stream) (handler ts.Handler) {
	handler = selectVideo(stream, t.strategy)
	return
}

// strategy creates the strategy for one video stream.
func (t *Trim) strategy() (s strategy) {
	s = trimStrategy{}
	return
}

// trimStuffing is the number of zero bytes written behind the last slice of
// a trimmed unit if that slice is not in the last row of its picture. A
// slice ends where the zero bits of the next start code begin. Behind the
// last row of a picture a decoder does not look for them, but a picture
// that lost its last rows now ends with a slice of another row, and a
// decoder that is handed one picture at a time (FFmpeg) would read past the
// end of the picture and reject that intact slice. Zero stuffing in front
// of a start code is always legal. Behind the last row it is left out: a
// strict decoder takes zero bytes there for the start of another slice that
// never comes.
//
// The same stuffing marks the places where something was removed behind a
// slice or in front of the first slice that is left (see appendTrimmed), so
// that the output is assessed as it was meant when it passes again.
const trimStuffing = 4

// trimStrategy is the strategy of the Trim fixer.
type trimStrategy struct{}

// conceal keeps a unit whose parts are all intact and drops the parts that
// are not from any other.
func (trimStrategy) conceal(a *assessment) (out outcome) {
	out = trimmed(a)
	return
}

// trimmed returns the outcome that keeps exactly the intact parts of a unit.
// A unit that the end of the input cut off is kept as it is: a recording
// normally ends in the middle of a picture, and that is no damage.
func trimmed(a *assessment) (out outcome) {
	if u := a.unit; u.Closed == ts.CloseEndOfStream && len(u.Gaps) == 0 && !u.HeaderLost {
		out.keep = true
		return
	}
	drop, changed := dropped(a)
	// A unit with a loss is written anew even if every part of it is
	// intact, so that its packets are continuous again.
	changed = changed || a.unit.HeaderLost || a.stray || len(a.unit.Gaps) > 0
	if !changed {
		out.keep = true
		return
	}
	out = replacement(a, appendTrimmed(nil, a, drop, 0, len(a.parts)))
	return
}

// dropped marks the parts of a unit that trimming leaves out: those that are
// not intact, and the headers of pictures that have no intact slice left. A
// picture without slices is no picture, and a decoder that splits the stream
// at the slices (FFmpeg) would decode the next picture with a mixture of
// both headers. marked reports that a part is marked.
func dropped(a *assessment) (drop []bool, marked bool) {
	drop = make([]bool, len(a.parts))
	for i := range a.parts {
		drop[i] = !a.parts[i].intact
		marked = marked || drop[i]
	}
	for index := range a.pictures {
		pic := &a.pictures[index]
		started, slices := pic.last, 0
		for i := pic.first; i < pic.last; i++ {
			switch p := &a.parts[i]; {
			case p.code == codePicture:
				started = min(started, i)
			case p.isSlice() && p.intact:
				slices++
			}
		}
		for i := started; slices == 0 && i < pic.last; i++ {
			drop[i] = true
			marked = true
		}
	}
	return
}

// appendTrimmed appends the parts from first to last (exclusive) of a unit
// that drop does not mark to dst. Zero stuffing (see trimStuffing) follows
// a slice that is not known to be in the last row of its picture if the
// parts end with it or if something was removed behind it, and a header if
// something was removed between it and a slice. The stuffing marks the
// place for the next assessment (see marked): there the parts that are
// adjacent now were not adjacent in the stream, and rows that do not follow
// each other are no sign of a loss.
func appendTrimmed(dst []byte, a *assessment, drop []bool, first int, last int) (payload []byte) {
	payload = dst
	// previous is the latest part that was appended, or nil.
	var previous *part
	for i := first; i < last; i++ {
		if drop[i] {
			continue
		}
		p := &a.parts[i]
		if previous != nil && !adjacent(previous, p) && (openSlice(a, previous) || (!previous.isSlice() && p.isSlice())) && !stuffed(payload) {
			payload = append(payload, make([]byte, trimStuffing)...)
		}
		payload = append(payload, a.unit.Payload[p.start:p.end]...)
		previous = p
	}
	if previous != nil && openSlice(a, previous) && !stuffed(payload) {
		payload = append(payload, make([]byte, trimStuffing)...)
	}
	return
}

// adjacent reports whether part q directly follows part p in the stream:
// in the same run between two boundaries, with nothing in between.
func adjacent(p *part, q *part) (ok bool) {
	ok = p.segment == q.segment && p.end == q.start
	return
}

// openSlice reports whether p is a slice that is not known to be in the last row
// of its picture.
func openSlice(a *assessment, p *part) (ok bool) {
	ok = p.isSlice()
	if ok && p.picture != noPicture {
		rows := len(a.pictures[p.picture].rows)
		ok = rows == 0 || p.row() != rows
	}
	return
}

// stuffed reports whether payload already ends with trimStuffing zero bytes.
func stuffed(payload []byte) (ok bool) {
	ok = len(payload) >= trimStuffing && onlyZeros(payload[len(payload)-trimStuffing:])
	return
}
