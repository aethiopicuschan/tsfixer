package video

import (
	"bytes"
	"io"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

// Freeze is a fixer that replaces every damaged picture of the video, and
// every picture that depends on it, by a copy of the last good picture.
type Freeze struct{}

// Ensure Freeze implements the Fixer interface
var _ types.StreamFixer = (*Freeze)(nil)

// NewFreeze creates a new instance of Freeze fixer.
func NewFreeze() *Freeze {
	return &Freeze{}
}

// Type returns the type of the fixer.
func (f *Freeze) Type() types.Type {
	return types.TypeVideo
}

// Name returns the name of the fixer.
func (f *Freeze) Name() string {
	return "freeze"
}

// Description returns the description of the fixer.
func (f *Freeze) Description() string {
	return "Replace damaged pictures and the pictures that depend on them with copies of the last good picture, so that block noise becomes a short freeze."
}

// Fix returns the input with the damage of its MPEG-2 video streams turned
// into short freezes. No picture is decoded or encoded again: a picture that
// cannot be shown correctly is replaced by a small synthesized picture that
// tells the decoder to repeat a reference picture.
//
//   - A damaged B picture is replaced alone, because no picture depends on
//     it. It repeats the nearer one of its two reference pictures.
//   - A damaged I or P picture is replaced together with every picture up
//     to the next intact I picture, and with the B pictures that follow that
//     I picture in the stream but are shown before it (they predict from the
//     replaced pictures unless the group is closed). All of them repeat the
//     last picture shown before the damage, so the video stands still and
//     then goes on with the I picture.
//   - Pictures that were lost entirely are counted from the decoding time
//     stamps and filled in with such pictures as new PES packets, so the
//     number of pictures and the PTS/DTS time line are those of the
//     undamaged stream. A hole in the time stamps only counts where
//     something tells of a loss (damage next to it, or packets lost on
//     another stream at that time). At most types.MaxFillTicks are filled
//     at one place, and nothing is filled across a discontinuity. A PES
//     packet that arrives behind its successor next to damage is removed,
//     because its place was filled by then.
//   - A PES packet that lost its first packets can leave its picture
//     behind the picture of the PES packet in front, in one unit. Each of
//     the two is treated as if it were alone, so an intact one stays.
//
// The video is interlaced: the two fields of a frame are taken a field
// period apart, and a frame that is simply shown again makes a moving scene
// flip between those two instants. The first picture that repeats an
// original frame therefore builds both of its fields from one field of that
// frame (the one shown last when it repeats an earlier picture, the one
// shown first when it repeats a later one), and the pictures behind it copy
// that picture, so a freeze shows a single instant. Such a picture has half
// the vertical resolution of the frame and takes about 9.5 kB at 1440x1080.
//
// A replaced I picture becomes a P picture: its group_of_pictures_header is
// dropped, its sequence_header stays, and the temporal_reference of the
// replaced pictures continues the numbering of the group before.
//
// What is not treated as damage: the pictures in front of the first intact
// I picture of a recording (it usually starts in the middle of a group) are
// only trimmed like the Trim fixer does it, and a picture that is cut off by
// the end of the input is kept as it is. The same goes for the pictures
// from a damaged picture that begins a sequence of another format up to the
// next intact I picture, because no picture of the new format exists to
// repeat. Packets that are still scrambled are no damage either: the PES
// packets they belong to pass through untouched.
//
// Limitations: inserted packets carry no PCR and sit where the surviving
// data resumes; the time stamps are right, a strict buffer model is not
// maintained. Input bytes outside the 188 byte packet grid (garbage in
// front of, between or behind the packets) are dropped, see ts.NewTransformer.
func (f *Freeze) Fix(input io.Reader) (output io.Reader, err error) {
	output = transform(input, f.strategy)
	return
}

// Select implements types.StreamFixer: it returns the handler for an MPEG-2
// video stream and nil for any other stream.
func (f *Freeze) Select(program ts.Program, stream ts.Stream) (handler ts.Handler) {
	handler = selectVideo(stream, f.strategy)
	return
}

// strategy creates the strategy for one video stream.
func (f *Freeze) strategy() (s strategy) {
	s = newFreezeStrategy(rowsKept)
	return
}

// rowRepair says what becomes of the damaged rows of a P or B picture that is
// otherwise usable.
type rowRepair uint8

const (
	// rowsKept does not repair rows: the picture is replaced as a whole.
	rowsKept rowRepair = iota
	// rowsCopied replaces them by unmoved copies of a reference picture.
	rowsCopied
	// rowsMoved replaces them by copies that follow the motion around them.
	rowsMoved
	// rowsChosen decides between the others for every picture (see choose).
	rowsChosen
)

// freezeStrategy is the strategy of the Freeze fixer, and with another value
// of rows the one of the Slice, the MV or the Auto fixer. It follows the
// pictures of one stream in decode order and knows at any time whether the
// reference pictures of the decoder are the ones the encoder meant.
type freezeStrategy struct {
	// rows tells whether and how a damaged P or B picture is repaired row by
	// row where that is possible, instead of being replaced.
	rows rowRepair
	// started reports that an intact I picture was seen, so that a decoder
	// has a picture to repeat. Until then units are only trimmed.
	started bool
	// poisoned reports that the latest reference picture is not the
	// original one. Every picture is replaced until the next intact I picture.
	poisoned bool
	// leading reports that the latest reference picture is an intact I
	// picture that ended a poisoned span, while the reference picture
	// before it is a replacement: the B pictures up to the next reference
	// picture are replaced.
	leading bool
	// evidence reports that the unit before was damaged or removed, which
	// allows reading a hole in the time stamps as lost pictures and a step
	// back as a PES packet that came too late.
	evidence bool
	// suspect reports that the unit before was accompanied by a loss on
	// another stream. A loss of 16 packets leaves no other trace, so this
	// is enough to read a hole in the time stamps as lost pictures.
	suspect bool
	// clock is the decode time of the latest picture of the output.
	clock ts.Timestamp
	// anchorTime is the decode time of the latest reference picture.
	anchorTime ts.Timestamp
	// reorder is the time between the decoding and the presentation of a
	// reference picture, which is the distance between two of them.
	reorder int64
	// anchors is the number of reference pictures a decoder holds (0 to 2).
	anchors int
	// forward and backward are the presentation times of the two latest
	// reference pictures: what a B picture can repeat.
	forward  ts.Timestamp
	backward ts.Timestamp
	// forwardStill and backwardStill report that the two fields of those
	// reference pictures show the same instant, as it is with a picture
	// that was synthesized or is a progressive frame. Such a picture can
	// be repeated as a frame.
	forwardStill  bool
	backwardStill bool
	// baseReference and baseTime are the temporal_reference and the
	// presentation time of the latest picture of the output, from which the
	// temporal_reference of a synthesized picture is counted.
	baseReference int
	baseTime      ts.Timestamp
	// template is the picture_coding_extension of the latest intact picture.
	template pictureCodingExtension
	// sequence is the sequence of the latest intact I picture.
	sequence sequence
	// flow is the motion of the latest reference picture if that is an
	// original P picture, else nil. It stands in for the motion of an I
	// picture, which has none.
	flow *motionField
	// renumbered is what has to be added to the temporal_reference of the
	// original pictures since the group_of_pictures_header of an I picture
	// was removed (see appendRecoded), up to the next I picture.
	renumbered int
}

// newFreezeStrategy creates the strategy for one video stream.
func newFreezeStrategy(rows rowRepair) (s *freezeStrategy) {
	s = &freezeStrategy{rows: rows}
	s.reset()
	return
}

// reset forgets what is known about the stream. It is followed anew from
// its next intact I picture.
func (s *freezeStrategy) reset() {
	s.started, s.poisoned, s.leading = false, false, false
	s.evidence, s.suspect = false, false
	s.clock = ts.NoTimestamp
	s.anchors = 0
	s.flow, s.renumbered = nil, 0
}

// conceal decides about one unit and remembers whether it gave evidence of
// a loss.
func (s *freezeStrategy) conceal(a *assessment) (out outcome) {
	out = s.decide(a)
	removed := !out.keep && len(out.pes) == 0
	s.evidence = a.damaged || removed || len(a.unit.Gaps) > 0
	s.suspect = len(a.unit.Suspects) > 0
	return
}

// decide places the unit on the time line, fills in the pictures lost in
// front of it and settles the picture of the unit itself.
func (s *freezeStrategy) decide(a *assessment) (out outcome) {
	u := a.unit
	if u.HeaderLost {
		// Without time stamps the remains cannot be placed. The pictures
		// they belonged to are filled in when the time line goes on.
		return
	}
	// mark reports that a hole in the time line is left open here.
	mark := false
	dts, pts := u.Header.DecodeTime(), u.Header.PTS
	if !pts.Valid() || u.Discontinuity || u.PCRDiscontinuity {
		s.reset()
	}
	if s.started && s.clock.Valid() {
		period := s.sequence.framePeriod
		delta := dts.Sub(s.clock)
		steps := int(roundDiv(delta, period))
		evidence := s.evidence || a.damaged || u.LostBefore > 0 || len(u.Gaps) > 0
		lost := evidence || s.suspect || len(u.Suspects) > 0
		switch {
		case delta > types.MaxFillTicks+period || delta < -types.MaxFillTicks:
			// Too long to be filled. If it is a loss, it stays one.
			mark = delta > 0 && lost
			s.reset()
		case steps <= 0 && evidence:
			// Damaged recordings hold PES packets that arrive behind
			// their successors or twice. The place of this one is taken.
			return
		case steps > 1 && lost:
			out.ahead = s.fill(u, steps-1)
		}
	}
	defer func() {
		out.markLoss = mark
	}()
	if pts.Valid() {
		s.clock = dts
	}
	var pic *picture
	if len(a.pictures) > 0 {
		pic = &a.pictures[0]
	}
	if !s.started && !s.start(a, pic) {
		ahead := out.ahead
		out = trimmed(a)
		out.ahead = ahead
		return
	}
	if !a.damaged && len(a.pictures) != 1 {
		// Not one picture in one PES packet: not a stream to count
		// pictures in.
		s.reset()
		out.keep = true
		return
	}
	if len(a.pictures) > 1 {
		s.settleEach(a, pts, dts, &out)
		return
	}
	s.settle(a, pic, pts, dts, true, &out)
	return
}

// settleEach settles the pictures of a damaged unit that holds more than one
// picture, one after the other. That is what a loss of the first packets of
// a PES packet leaves: the pictures behind the loss join the unit in front.
// The pictures behind the first one have no time stamps of their own; they
// follow it a frame period apart, and a reference picture among them is
// presented as long after it is decoded as the latest one. Whatever becomes
// of them goes into the one PES packet of the unit, like the Trim fixer
// leaves them there.
func (s *freezeStrategy) settleEach(a *assessment, pts ts.Timestamp, dts ts.Timestamp, out *outcome) {
	var payload []byte
	drop, _ := dropped(a)
	for index := range a.pictures {
		pic := &a.pictures[index]
		if index > 0 {
			dts = dts.Add(s.sequence.framePeriod)
			pts = s.presentation(pic, dts)
			s.clock = dts
		}
		if !s.started {
			// The stream was reset by a picture in front.
			payload = appendTrimmed(payload, a, drop, pic.first, pic.last)
			continue
		}
		var settled outcome
		s.settle(a, pic, pts, dts, false, &settled)
		for _, pes := range settled.pes {
			payload = append(payload, pes.Payload...)
		}
	}
	ahead := out.ahead
	*out = replacement(a, payload)
	out.ahead = ahead
}

// presentation returns the presentation time of a picture behind the first
// one of its unit, which has no time stamps of its own, from its decode time.
// A picture without headers is a reference picture if the pattern of the
// stream says so (see fill).
func (s *freezeStrategy) presentation(pic *picture, dts ts.Timestamp) (pts ts.Timestamp) {
	pts = dts
	reference := pic.decodable && pic.header.codingType != pictureTypeB
	if !pic.decodable {
		period := s.sequence.framePeriod
		distance := max(roundDiv(s.reorder, period), 1)
		reference = roundDiv(dts.Sub(s.anchorTime), period)%distance == 0
	}
	if reference {
		pts = dts.Add(s.reorder)
	}
	return
}

// start begins to follow the stream if the unit is an intact I picture of
// a sequence that can be synthesized for.
func (s *freezeStrategy) start(a *assessment, pic *picture) (ok bool) {
	ok = !a.damaged && len(a.pictures) == 1 && pic.frame() && pic.header.codingType == pictureTypeI &&
		pic.hasSequence && pic.sequence.addressable() && pic.sequence.framePeriod > 0 &&
		a.unit.Header.PTS.Valid()
	if ok {
		s.started = true
		s.sequence = pic.sequence
	}
	return
}

// settle decides what becomes of a picture of a unit that has its place on
// the time line at pts and dts. If whole is set, the unit holds no other
// picture, and pic is that picture or nil if there is none. Otherwise the
// unit holds more pictures (see settleEach), and out only receives PES
// packets, of which nothing but the payload counts.
func (s *freezeStrategy) settle(a *assessment, pic *picture, pts ts.Timestamp, dts ts.Timestamp, whole bool, out *outcome) {
	u := a.unit
	codingType := s.codingType(pic, pts, dts)
	// usable reports that the picture is complete, whatever follows it in
	// the unit.
	usable := !a.damaged || (pic != nil && pic.frame() && pic.missing == 0 && len(pic.rows) > 0)
	bidirectional := codingType == pictureTypeB
	replaced := s.poisoned || (bidirectional && s.leading)
	// after is the sequence in force behind the headers of the picture.
	after := a.after
	if !whole && pic.hasSequence {
		after.sequence, after.hasSequence = pic.sequence, true
	}
	if after.hasSequence && after.sequence != s.sequence && (codingType != pictureTypeI || !usable) {
		// A sequence of another format began with a picture that cannot
		// be used. No picture of that format exists to repeat, and a
		// picture of the old format behind the new sequence_header would
		// be invalid: the stream is only trimmed up to its next intact I
		// picture.
		s.reset()
		if !whole {
			drop, _ := dropped(a)
			out.pes = []ts.PES{{Payload: appendTrimmed(nil, a, drop, pic.first, pic.last)}}
			return
		}
		ahead := out.ahead
		*out = trimmed(a)
		out.ahead = ahead
		return
	}
	if a.damaged && u.Closed == ts.CloseEndOfStream && len(u.Gaps) == 0 && !replaced {
		// Cut off by the end of the recording, not by a loss.
		if !whole {
			out.pes = []ts.PES{{Payload: pictureBytes(a, pic)}}
			return
		}
		out.keep = true
		return
	}
	// motion is what the missing rows follow if the picture is repaired, or
	// nil if they are unmoved copies.
	var motion *motionField
	repair := false
	if !usable && !replaced && pic != nil && (repairable(pic) || (recodable(pic) && pic.sequence == s.sequence)) {
		motion, repair = s.repair(a, pic, pts)
	}
	if codingType == pictureTypeI {
		if repair && s.recoded(a, pic, motion, pts, dts, out) {
			return
		}
		repair = false
	}
	switch {
	case codingType == pictureTypeI && usable:
		renewed := pic.sequence != s.sequence
		s.sequence = pic.sequence
		s.leading = s.poisoned && !renewed && !closedGroup(a, pic)
		s.poisoned = false
		s.renumbered = 0
		s.anchor(pts, dts, pic.extension.progressiveFrame)
		s.intact(a, pic, pts, out)
	case !bidirectional && usable && !replaced:
		s.leading = false
		s.anchor(pts, dts, pic.extension.progressiveFrame)
		s.flow = newMotionField(a, pic, references{1, 1})
		s.intact(a, pic, pts, out)
	case !bidirectional && repair:
		s.leading = false
		s.anchor(pts, dts, pic.extension.progressiveFrame)
		s.flow = newMotionField(a, pic, references{1, 1})
		s.repaired(a, pic, motion, pts, out)
	case !bidirectional:
		// The sequence_header of a replaced I picture stays, its
		// group_of_pictures_header goes.
		var payload []byte
		first, last := 0, 0
		if pic != nil {
			first, last = pic.first, pic.last
		}
		for i := first; i < last; i++ {
			p := &a.parts[i]
			if p.code == codeGroup || p.code == codePicture {
				break
			}
			if p.intact {
				payload = append(payload, u.Payload[p.start:p.end]...)
			}
		}
		payload = s.synthesize(payload, true, pts, dts)
		out.pes = []ts.PES{{RawHeader: u.RawHeader, Payload: payload}}
	case usable && !replaced:
		s.intact(a, pic, pts, out)
	case repair:
		s.repaired(a, pic, motion, pts, out)
	default:
		payload := s.synthesize(nil, false, pts, dts)
		out.pes = []ts.PES{{RawHeader: u.RawHeader, Payload: payload, RandomAccess: u.RandomAccess}}
	}
}

// pictureBytes returns the bytes of the unit of a from the first part of pic
// up to the first part behind it, whatever they hold.
func pictureBytes(a *assessment, pic *picture) (data []byte) {
	end := len(a.unit.Payload)
	if pic.last < len(a.parts) {
		end = a.parts[pic.last].start
	}
	data = a.unit.Payload[a.parts[pic.first].start:end]
	return
}

// codingType returns the picture_coding_type of pic, which is presented at
// pts and decoded at dts: the one of its header, or, if the header is lost,
// what the time stamps tell. A reference picture is decoded before it is
// presented, a B picture is not.
func (s *freezeStrategy) codingType(pic *picture, pts ts.Timestamp, dts ts.Timestamp) (codingType uint8) {
	if pic != nil && pic.decodable {
		codingType = pic.header.codingType
		if codingType != pictureTypeI && codingType != pictureTypeB {
			codingType = pictureTypeP
		}
		return
	}
	codingType = pictureTypeB
	if s.reorder == 0 || dts != pts {
		codingType = pictureTypeP
	}
	return
}

// closedGroup reports whether the group_of_pictures_header in front of pic
// says closed_gop, which means that the B pictures behind the I picture do
// not use the reference picture in front of it.
func closedGroup(a *assessment, pic *picture) (closed bool) {
	for i := pic.first; i < pic.last; i++ {
		if p := &a.parts[i]; p.code == codeGroup && p.intact {
			header, _, _ := parseGroupHeader(p.data(a.unit.Payload))
			closed = header.closedGOP
		}
	}
	return
}

// anchor records a reference picture of the output. still tells that its
// two fields show the same instant.
func (s *freezeStrategy) anchor(pts ts.Timestamp, dts ts.Timestamp, still bool) {
	s.forward, s.backward = s.backward, pts
	s.forwardStill, s.backwardStill = s.backwardStill, still
	s.anchors = min(s.anchors+1, 2)
	s.anchorTime = dts
	s.reorder = pts.Sub(dts)
	s.flow = nil
}

// intact passes on a complete picture: the unit as it is, or the picture
// alone if the unit holds more than it.
func (s *freezeStrategy) intact(a *assessment, pic *picture, pts ts.Timestamp, out *outcome) {
	s.number(pic, pts)
	s.template = pic.extension
	if !a.damaged {
		if s.renumbered == 0 {
			out.keep = true
			return
		}
		payload := bytes.Clone(a.unit.Payload)
		renumber(payload, s.renumbered)
		out.pes = []ts.PES{{RawHeader: a.unit.RawHeader, Payload: payload, RandomAccess: a.unit.RandomAccess}}
		return
	}
	s.repaired(a, pic, nil, pts, out)
}

// number records the place of an original picture in the numbering of the
// output.
func (s *freezeStrategy) number(pic *picture, pts ts.Timestamp) {
	s.baseReference, s.baseTime = (pic.header.temporalReference+s.renumbered)&temporalReferenceMask, pts
}

// reference returns the temporal_reference of a picture that is shown at pts
// and continues the numbering of the output.
func (s *freezeStrategy) reference(pts ts.Timestamp) (number int) {
	number = (s.baseReference + int(roundDiv(pts.Sub(s.baseTime), s.sequence.framePeriod))) & temporalReferenceMask
	return
}

// repair decides whether the missing rows of a repairable or recodable picture
// are replaced, and by what: copies that follow motion, or unmoved ones if it
// is nil. ok is false if the picture has to be replaced as a whole.
func (s *freezeStrategy) repair(a *assessment, pic *picture, pts ts.Timestamp) (motion *motionField, ok bool) {
	rows := s.rows
	if rows == rowsKept {
		return
	}
	switch {
	case rows == rowsCopied:
	case pic.header.codingType == pictureTypeI:
		motion = s.flow
	default:
		motion = newMotionField(a, pic, s.referencesOf(pts))
	}
	if rows == rowsChosen {
		if motion == nil {
			// Nothing tells how much the scene moves.
			return
		}
		rows = motion.choose(pic)
		ok = rows != rowsKept
	} else {
		// A band of more than half of a picture is no band any more, and the
		// pictures up to the next I picture would build upon it.
		ok = pic.header.codingType == pictureTypeB || 2*pic.missing <= len(pic.rows)
	}
	if rows != rowsMoved {
		motion = nil
	}
	return
}

// recoded passes on a recodable I picture as a P picture with its missing rows
// replaced like those of one. ok is false if that is not possible.
func (s *freezeStrategy) recoded(a *assessment, pic *picture, motion *motionField, pts ts.Timestamp, dts ts.Timestamp, out *outcome) (ok bool) {
	if motion != nil && (pic.extension.concealmentMotionVectors || pic.extension.framePredFrameDCT && !motion.pic.extension.framePredFrameDCT) {
		// The picture has no room for vectors like these.
		motion = nil
	}
	number := s.reference(pts)
	payload, ok := appendRecoded(nil, a, pic, number, motion)
	if !ok {
		return
	}
	s.leading = false
	s.renumbered = number - pic.header.temporalReference
	s.number(pic, pts)
	s.template = pic.extension
	s.anchor(pts, dts, pic.extension.progressiveFrame)
	out.pes = []ts.PES{{RawHeader: a.unit.RawHeader, Payload: payload}}
	return
}

// repaired passes on the picture with its missing rows, if any, replaced by
// copies that follow motion, or by unmoved ones if it is nil.
func (s *freezeStrategy) repaired(a *assessment, pic *picture, motion *motionField, pts ts.Timestamp, out *outcome) {
	s.number(pic, pts)
	u := a.unit
	payload := appendRepaired(nil, a, pic, motion)
	if s.renumbered != 0 {
		renumber(payload, s.renumbered)
	}
	out.pes = []ts.PES{{RawHeader: u.RawHeader, Payload: payload, RandomAccess: u.RandomAccess}}
}

// synthesize appends a picture that repeats a reference picture to dst and
// records it.
//
//   - A reference picture (reference set) becomes a P picture that repeats
//     the reference picture before it and poisons what follows.
//   - A B picture of a frozen stretch repeats the latest reference picture,
//     which is such a P picture. In the stream it follows that picture, but
//     it is shown before it and behind the last original picture, of which
//     the P picture shows the last field: it must not show the original
//     frame with its earlier field again.
//   - A B picture behind the I picture that ends a frozen stretch repeats
//     the reference picture before the I picture, which holds the still.
//   - Any other B picture repeats the nearer one of its reference pictures,
//     so that the display never steps back in time.
//
// A picture that repeats an original interlaced frame takes one field of
// it for both of its own: the field shown last if the frame is shown before
// the picture, the field shown first if it is shown after it.
func (s *freezeStrategy) synthesize(dst []byte, reference bool, pts ts.Timestamp, dts ts.Timestamp) (payload []byte) {
	p := repeatPicture{
		temporalReference: s.reference(pts),
		codingType:        pictureTypeB,
		extension:         s.template,
		mbWidth:           s.sequence.mbWidth,
		mbHeight:          s.sequence.mbHeight,
	}
	// still tells that the picture to repeat shows a single instant.
	still := s.forwardStill
	switch {
	case reference:
		p.codingType = pictureTypeP
		still = s.backwardStill
		s.anchor(pts, dts, true)
		s.poisoned, s.leading = true, false
	case s.anchors < 2 || s.poisoned:
		p.backward = true
		still = s.backwardStill
	case !s.leading:
		if p.backward = s.backward.Sub(pts) < pts.Sub(s.forward); p.backward {
			still = s.backwardStill
		}
	}
	if !still {
		// The field shown last of a top field first frame is the bottom
		// field.
		p.field = fieldCopyBottom
		if s.template.topFieldFirst == p.backward {
			p.field = fieldCopyTop
		}
	}
	s.baseReference, s.baseTime = p.temporalReference, pts
	payload = appendRepeatPicture(dst, p)
	return
}

// fill synthesizes the count pictures that were lost in front of u, one PES
// packet each. Their kinds follow the pattern of the stream: a reference
// picture every reorder ticks, counted from the latest one, and B pictures
// between them.
func (s *freezeStrategy) fill(u *ts.Unit, count int) (pes []ts.PES) {
	period := s.sequence.framePeriod
	distance := max(roundDiv(s.reorder, period), 1)
	for range count {
		dts := s.clock.Add(period)
		s.clock = dts
		header := u.Header
		header.PTS, header.DTS = dts, ts.NoTimestamp
		reference := roundDiv(dts.Sub(s.anchorTime), period)%distance == 0
		if reference && s.reorder > 0 {
			header.PTS, header.DTS = dts.Add(s.reorder), dts
		}
		pes = append(pes, ts.PES{Header: header, Payload: s.synthesize(nil, reference, header.PTS, dts)})
	}
	return
}

// roundDiv returns value divided by a positive divisor, rounded to the
// nearest integer.
func roundDiv(value int64, divisor int64) (quotient int64) {
	value += divisor / 2
	quotient = value / divisor
	if value%divisor < 0 {
		quotient--
	}
	return
}
