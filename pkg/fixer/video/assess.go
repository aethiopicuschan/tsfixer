package video

import (
	"bytes"
	"sync"

	"github.com/aethiopicuschan/m2vsyntax"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

const (
	// noPicture is the owner of a part that belongs to no picture header of
	// its unit.
	noPicture = -1
	// unknownDelta is the decode time distance to the next unit when it
	// cannot be told.
	unknownDelta int64 = -1
	// unknownCount is a number of pictures that cannot be told.
	unknownCount = -1
	// temporalReferenceMask is the range of temporal_reference.
	temporalReferenceMask = 0x3FF
)

// reference describes a reference picture (I or P) that was seen in decode
// order.
type reference struct {
	// valid reports that such a picture was seen.
	valid bool
	// temporalReference is its temporal_reference.
	temporalReference int
	// group is the number of the group of pictures it belongs to.
	group uint64
}

// decodeState is what a decoder remembers from one picture to the next, as
// far as the fixers need it. It is advanced by assess in decode order.
type decodeState struct {
	// sequence is the sequence in force. It is only meaningful if
	// hasSequence is set, which is not the case before the first sequence
	// header of a recording.
	sequence    sequence
	hasSequence bool
	// legacy reports that the latest sequence header had no
	// sequence_extension, which makes the stream MPEG-1 video. Such a
	// stream is never modified.
	legacy bool
	// unaligned reports that a PES packet began with slices of a picture
	// that started in an earlier PES packet although nothing was lost. The
	// fixers rely on a picture not crossing a PES packet boundary, so such a
	// stream is never modified. The unit in front of such a PES packet
	// already counts, which is why assess looks at the next unit.
	unaligned bool
	// group counts the group_of_pictures_headers seen so far.
	group uint64
	// last is the reference picture decoded most recently: the backward
	// reference of a B picture that follows.
	last reference
	// previous is the reference picture decoded before last: the forward
	// reference of a B picture that follows.
	previous reference
}

// part is an element of a unit together with the verdict of the assessment.
type part struct {
	element
	// picture is the index into assessment.pictures of the picture the part
	// belongs to, or noPicture for data whose picture header is not there.
	picture int
	// intact reports that the element is complete and can be decoded: a
	// header parses, a slice is terminated and well-formed, and whatever it
	// depends on is intact as well. A part that is not intact must not
	// reach a decoder.
	intact bool
	// checked reports that the syntax of the slice was read (see
	// m2vsyntax.Slice), which is the case for a terminated slice of a
	// picture that can be verified. Its verdict went into intact.
	checked bool
	// firstColumn and lastColumn are the columns of the first and the last
	// macroblock of a slice that was checked and found well-formed.
	firstColumn int
	lastColumn  int
}

// picture is the assessment of one coded picture within a unit.
type picture struct {
	// first and last delimit the parts of the picture: parts[first:last].
	first int
	last  int
	// firstSlice is the index of its first slice part, or last if it has none.
	firstSlice int
	// header is the picture_header. It is only meaningful if decodable is set.
	header pictureHeader
	// extension is the picture_coding_extension. It is only meaningful if
	// decodable is set.
	extension pictureCodingExtension
	// decodable reports that the picture_header and the
	// picture_coding_extension are intact. If they are not, nothing of the
	// picture is intact.
	decodable bool
	// sequence is the sequence in force for the picture. It is only
	// meaningful if hasSequence is set.
	sequence    sequence
	hasSequence bool
	// group reports that an intact group_of_pictures_header precedes the
	// picture in the unit.
	group bool
	// rows tells for every macroblock row whether intact slices cover it.
	// rows[0] is row 1. Its length is sequence.mbHeight, or 0 when the rows
	// cannot be checked (unknown sequence, field picture).
	rows []bool
	// missing is the number of rows without intact slices.
	missing int
	// backward reports, for a B picture, that the reference picture
	// displayed after it is nearer in time than the one displayed before it,
	// or that it is the only one known.
	backward bool
	// quantiserScaleCode is the quantiser_scale_code of the first intact
	// slice, or 0.
	quantiserScaleCode uint8
	// syntax holds what the syntax of the slices of the picture depends on.
	// It is only meaningful if verifiable returns true.
	syntax m2vsyntax.Picture
}

// verifiable reports whether the syntax of the slices of the picture can be
// read: it takes a frame picture with intact headers in a known sequence of
// the 4:2:0 format.
func (p *picture) verifiable() (ok bool) {
	ok = p.frame() && p.hasSequence && p.sequence.addressable() && p.sequence.chromaFormat == uint8(m2vsyntax.Chroma420)
	return
}

// frame reports whether the picture is a frame picture. Field pictures are
// never modified.
func (p *picture) frame() (ok bool) {
	ok = p.decodable && p.extension.pictureStructure == structureFrame
	return
}

// assessment is the result of checking the structure of one unit.
type assessment struct {
	// unit is the unit that was assessed.
	unit *ts.Unit
	// parts lists the start code elements of the unit in order.
	parts []part
	// pictures lists the pictures that start in the unit, in order. An
	// intact stream of the kind the fixers handle has exactly one.
	pictures []picture
	// damaged reports that the unit cannot be decoded as it is: a part is
	// not intact, a picture lacks rows or its headers, stray bytes follow a
	// loss, or the PES header is lost. It is the verdict of the structure check and does not depend on
	// ts.Unit.Gaps being present.
	damaged bool
	// stray reports that bytes follow a loss that belong to no start code:
	// the end of something whose beginning is lost. They must not stay
	// where they are, behind an element they do not belong to.
	stray bool
	// orphans reports that the unit holds slices of a picture whose header
	// was lost, so at least one picture is missing behind the pictures of
	// the unit.
	orphans bool
	// untouchable reports that the fixers must keep the unit as it is:
	// MPEG-1 video, pictures that are not aligned with PES packets, field
	// pictures, a sequence too large for plain slice start codes, a piece
	// of a PES packet that was split, or packets that are still scrambled.
	untouchable bool
	// nextDelta is the decode time of the next unit minus the one of this
	// unit in 90 kHz ticks, or unknownDelta if there is no next unit or the
	// time stamps cannot be compared.
	nextDelta int64
	// lostAfter is the number of pictures missing between the pictures of
	// this unit and the one of the next unit according to nextDelta and the
	// frame period (0 if none), or unknownCount. Every picture that starts
	// in the unit takes one frame period. It is a plain time stamp
	// difference: a fixer should only act on it when damaged, orphans or
	// ts.Unit.LostBefore of the next unit give evidence of a loss.
	lostAfter int
	// before is the decode state the unit was assessed with.
	before decodeState
	// after is the decode state behind the unit.
	after decodeState
}

// intact reports whether every part of the unit is intact.
func (a *assessment) intact() (ok bool) {
	for i := range a.parts {
		if !a.parts[i].intact {
			return
		}
	}
	ok = true
	return
}

// assessor checks units and owns the buffers that are reused between them.
//
// A ts.Suspect is no boundary for the start code scan: it only tells that
// another PID lost packets at that time. If the video lost packets as well
// without a gap (a multiple of 16), start codes are missing, which the row
// check finds, or a slice is cut, which its syntax shows.
type assessor struct {
	elements   []element
	boundaries []int
	slice      m2vsyntax.Slice
}

// breaks returns the offsets of u at which the start code scan has to
// restart: its gaps.
func (c *assessor) breaks(u *ts.Unit) (offsets []int) {
	offsets = c.boundaries[:0]
	for _, gap := range u.Gaps {
		offsets = append(offsets, gap.Offset)
	}
	c.boundaries = offsets
	return
}

// assess checks the structure of u, which follows state in decode order.
// next is the unit behind u, or nil if it is not known.
//
// The check does not rely on ts.Unit.Gaps to find damage, because a loss of
// a multiple of 16 packets leaves no gap. It splits the payload into start
// code elements per run between two gaps (see breaks) and then decides
// for every element whether a decoder can use it:
//
//   - A header must parse and be followed by nothing but zero stuffing up to
//     the next start code or the end of its run. Its syntax tells where it
//     ends, so it needs no start code behind it to be complete.
//   - A slice must be terminated by a start code in its run and its syntax
//     must be well-formed (see m2vsyntax.Slice): the macroblocks are
//     counted and every variable length code is read, without decoding
//     anything. This also finds the loss that leaves no other trace, a
//     multiple of 16 packets from the middle of one slice. A slice that
//     runs into a loss counts as terminated if its syntax ends with the
//     last macroblock of its row. The slices of a row together must cover
//     it from the first to the last macroblock. A row with a broken slice
//     is given up as a whole. A well-formed slice that two pieces of rows
//     form is told by what follows it (see spliced).
//   - Other start codes must be allowed where they stand (see allowed): the
//     bytes around a loss of 16 packets can form any code.
//   - Where the syntax cannot be read (a chrominance format other than
//     4:2:0), a slice must instead be followed, in its run, by a slice of
//     the same or the next row, or by the end of the picture if it is in
//     the last row, and the first slice behind a break must begin its row.
//   - A slice needs an intact picture_header and picture_coding_extension.
//     After a boundary or a row jump the slices belong to the same picture
//     only if the unit as a whole is coherent (see coherent) or the jump is
//     where the Trim fixer removed rows; otherwise they are orphans.
func (c *assessor) assess(u *ts.Unit, state decodeState, next *ts.Unit) (a *assessment) {
	a = &assessment{unit: u, nextDelta: unknownDelta, lostAfter: unknownCount, before: state}
	if continues(u) {
		state.unaligned = true
	}
	a.nextDelta = decodeDelta(u, next)
	if period := state.sequence.framePeriod; state.hasSequence && period > 0 && a.nextDelta > 0 {
		a.lostAfter = int((a.nextDelta+period/2)/period) - 1
	}
	if u.Continuation || u.Closed == ts.CloseSplit || scrambled(u) {
		// A picture of several megabytes or a stalled stream: nothing the
		// fixers were made for. Scrambled packets are not lost either:
		// their data is there and only a descrambler can tell what it is,
		// so nothing of such a unit may be rewritten. The reference
		// pictures are unknown behind it.
		a.untouchable = true
		state.last, state.previous = reference{}, reference{}
		a.after = state
		return
	}
	// The end of the input is no damage, and neither is the next PES packet.
	cleanEnd := u.Closed == ts.CloseNextStart || u.Closed == ts.CloseEndOfStream
	c.elements = scanElements(c.elements, u.Payload, c.breaks(u), cleanEnd)
	a.parts = make([]part, len(c.elements))
	for i, e := range c.elements {
		a.parts[i] = part{element: e, picture: noPicture}
	}
	if next != nil && continues(next) {
		state.unaligned = true
	}
	a.attribute(&state, &c.slice)
	a.judge(&state)
	if a.lostAfter > 0 && len(a.pictures) > 1 {
		// The pictures behind the first one of the unit take their places
		// on the time line: a loss of the first packets of PES packets
		// joins their pictures to the unit in front.
		a.lostAfter = max(a.lostAfter-(len(a.pictures)-1), 0)
	}
	a.after = state
	return
}

// scrambled reports whether u holds packets that are still scrambled.
func scrambled(u *ts.Unit) (ok bool) {
	for _, gap := range u.Gaps {
		if gap.Cause&ts.CauseScrambled != 0 {
			ok = true
			return
		}
	}
	return
}

// continues reports whether u begins with a slice although no packet is
// missing in front of it, which means that it continues the picture of the
// PES packet before it: the stream does not align its pictures with its PES
// packets.
func continues(u *ts.Unit) (ok bool) {
	if u.LostBefore > 0 || u.HeaderLost || u.Continuation {
		return
	}
	head := u.Payload
	if len(u.Gaps) > 0 {
		head = head[:u.Gaps[0].Offset]
	}
	index := bytes.Index(head, startCodePrefix)
	if index < 0 || index+startCodeSize > len(head) {
		return
	}
	code := head[index+3]
	ok = code >= codeSliceFirst && code <= codeSliceLast
	return
}

// decodeDelta returns the decode time of next minus the one of u, or
// unknownDelta if the two cannot be compared or do not advance.
func decodeDelta(u *ts.Unit, next *ts.Unit) (delta int64) {
	delta = unknownDelta
	if next == nil || u.HeaderLost || next.HeaderLost || next.Continuation {
		return
	}
	if u.Discontinuity || next.Discontinuity || next.PCRDiscontinuity {
		return
	}
	from, to := u.Header.DecodeTime(), next.Header.DecodeTime()
	if !from.Valid() || !to.Valid() {
		return
	}
	if d := to.Sub(from); d > 0 {
		delta = d
	}
	return
}

// coherent reports whether the slices of the unit can all be trusted to
// belong to the one picture that starts in it, even those behind a boundary
// or a row jump. That takes three things: the next unit is the next picture
// by its decode time, so no picture start was lost in between; the rows only
// ever ascend; and the last slice is in the last row. Real recordings hold
// units in which pieces of other pictures follow a loss, and a slice decoded
// with the headers of another picture is garbage, so anything less than this
// makes the slices behind the first break orphans.
func (a *assessment) coherent(state *decodeState) (ok bool) {
	if !state.hasSequence || a.nextDelta <= 0 || a.nextDelta > state.sequence.framePeriod {
		return
	}
	pictures, row := 0, 0
	for i := range a.parts {
		p := &a.parts[i]
		switch {
		case p.code == codePicture:
			pictures++
			if pictures > 1 || row > 0 {
				return
			}
		case p.isSlice():
			adjacent := i > 0 && a.parts[i-1].segment == p.segment && a.parts[i-1].end == p.start
			if p.row() < row || (p.row() == row && !adjacent) {
				return
			}
			row = p.row()
		}
	}
	ok = pictures == 1 && row == state.sequence.mbHeight
	return
}

// attribute walks the parts in order, parses the headers, opens a picture at
// every picture start and assigns the parts to their pictures. slice is
// where the slices are parsed into; nothing of it is used afterwards.
func (a *assessment) attribute(state *decodeState, slice *m2vsyntax.Slice) {
	payload := a.unit.Payload
	// coherent is asked for when the first slice needs it. By then the
	// headers in front of the slices are read, so that a sequence that
	// begins in this unit counts with its own number of rows.
	coherent := sync.OnceValue(func() (ok bool) {
		ok = a.coherent(state)
		return
	})
	current := noPicture
	// open reports that the current picture has no picture_header yet, so
	// that further sequence and group headers belong to it.
	open := false
	lastRow := 0
	segment := 0
	// pendingSequence is the sequence_header that waits for its extension.
	var pendingSequence sequenceHeader
	pendingAt := noPicture
	begin := func(i int) {
		if current != noPicture && open {
			return
		}
		a.pictures = append(a.pictures, picture{first: i, last: i, firstSlice: noPicture})
		current = len(a.pictures) - 1
		open = true
		lastRow = 0
	}
	for i := range a.parts {
		p := &a.parts[i]
		crossed := p.segment != segment
		segment = p.segment
		data := p.data(payload)
		// follows reports that the part in front is intact and adjacent, so
		// that an extension or user data can be told to belong to it.
		follows := i > 0 && a.parts[i-1].intact && !crossed && a.parts[i-1].end == p.start
		sequenceExtension := p.code == codeExtension && extensionIdentifier(data) == extensionSequence
		if follows && pendingAt == i-1 && !sequenceExtension {
			// A sequence header that is not followed by its extension
			// although nothing is missing: this is MPEG-1 video.
			state.legacy = true
			state.hasSequence = false
		}
		switch {
		case p.isSlice():
			row := p.row()
			if current != noPicture {
				jump := row != lastRow && row != lastRow+1
				// A well-formed slice that is followed at once by a
				// slice of a later row is what a picture looks like
				// whose broken rows were removed before (the Trim
				// fixer): nothing is missing between the two but whole
				// rows. So is a header that the Trim fixer marked
				// because it removed the rows behind it.
				previous := &a.parts[max(i-1, 0)]
				removed := jump && row > lastRow && !crossed && i > 0 && previous.picture == current && previous.intact &&
					((previous.isSlice() && previous.checked) || (previous.end == p.start && marked(previous.data(payload))))
				if open || ((crossed || jump) && !removed && (!coherent() || row <= lastRow)) {
					// The picture header of these slices is not the one
					// in front of them.
					current = noPicture
				}
			}
			if current == noPicture {
				a.orphans = true
				continue
			}
			p.picture = current
			p.intact = p.terminated && len(data) >= 2
			lastRow = row
			pic := &a.pictures[current]
			if pic.firstSlice == noPicture {
				pic.firstSlice = i
			}
			if pic.verifiable() && len(data) >= 2 {
				ok := slice.Parse(data, pic.syntax) == nil
				// A slice that runs into a loss is complete all the same
				// if its syntax ends with the last macroblock of the row
				// and nothing but zero bits follows: what was lost began
				// behind it.
				if p.terminated || (ok && slice.LastColumn == pic.sequence.mbWidth-1) {
					p.checked = true
					p.firstColumn, p.lastColumn, p.intact = slice.FirstColumn, slice.LastColumn, ok
				}
			}
		case p.code == codeSequence:
			begin(i)
			p.picture = current
			header, size, ok := parseSequenceHeader(data)
			p.intact = ok && onlyZeros(data[size:])
			pendingAt = noPicture
			if p.intact {
				pendingSequence, pendingAt = header, i
			}
		case p.code == codeGroup:
			begin(i)
			p.picture = current
			_, size, ok := parseGroupHeader(data)
			p.intact = ok && onlyZeros(data[size:])
			if p.intact {
				state.group++
				a.pictures[current].group = true
			}
		case p.code == codePicture:
			begin(i)
			p.picture = current
			open = false
			header, size, ok := parsePictureHeader(data)
			p.intact = ok && onlyZeros(data[size:])
			a.pictures[current].header = header
		case sequenceExtension:
			if current == noPicture || !follows || pendingAt != i-1 {
				continue
			}
			p.picture = current
			extension, size, ok := parseSequenceExtension(data)
			p.intact = ok && onlyZeros(data[size:])
			if p.intact {
				state.sequence = newSequence(pendingSequence, extension)
				state.hasSequence = true
				state.legacy = false
			}
		case p.code == codeExtension && extensionIdentifier(data) == extensionPictureCoding:
			if current == noPicture || !follows || a.parts[i-1].code != codePicture {
				continue
			}
			p.picture = current
			extension, size, ok := parsePictureCodingExtension(data)
			p.intact = ok && onlyZeros(data[size:])
			if p.intact {
				pic := &a.pictures[current]
				pic.extension = extension
				pic.decodable = true
				pic.sequence, pic.hasSequence = state.sequence, state.hasSequence
				pic.syntax = m2vsyntax.Picture{
					CodingType:               m2vsyntax.PictureCodingType(pic.header.codingType),
					Structure:                m2vsyntax.PictureStructure(extension.pictureStructure),
					FCode:                    extension.fCode,
					FramePredFrameDCT:        extension.framePredFrameDCT,
					ConcealmentMotionVectors: extension.concealmentMotionVectors,
					IntraVLCFormat:           extension.intraVLCFormat,
					ChromaFormat:             m2vsyntax.ChromaFormat(state.sequence.chromaFormat),
					MBWidth:                  state.sequence.mbWidth,
				}
				a.reference(pic, state)
			}
		default:
			// Other extensions, user data, sequence_end_code: they belong
			// to what they follow, where they may stand at all.
			if current == noPicture || !follows || !allowed(p.code, a.pictures[current].firstSlice != noPicture) {
				continue
			}
			p.picture = current
			p.intact = p.terminated
		}
		if current != noPicture {
			a.pictures[current].last = i + 1
		}
	}
	for i := range a.pictures {
		if pic := &a.pictures[i]; pic.firstSlice == noPicture {
			pic.firstSlice = pic.last
		}
	}
}

// reference records a decodable picture in the decode state: a B picture
// learns which of its reference pictures is the nearer one, and an I or P
// picture becomes the latest reference picture.
func (a *assessment) reference(pic *picture, state *decodeState) {
	if pic.header.codingType == pictureTypeB {
		distance := (state.last.temporalReference - pic.header.temporalReference) & temporalReferenceMask
		near := state.last.group == state.group && distance == 1
		pic.backward = state.last.valid && (near || !state.previous.valid)
		return
	}
	state.previous = state.last
	state.last = reference{valid: true, temporalReference: pic.header.temporalReference, group: state.group}
}

// allowed reports whether a start code other than those of slices and of the
// headers that begin a picture may stand within a picture (ISO/IEC 13818-2,
// 6.2.2): sequence_end_code anywhere, user data and extensions only in front
// of the first slice (afterSlices tells that slices precede it). Any other
// code is what the bytes around a loss of a multiple of 16 transport
// packets form, which leaves no gap. A decoder that splits the stream into
// pictures (FFmpeg) ends the picture at such a code and drops the slices
// behind it.
func allowed(code byte, afterSlices bool) (ok bool) {
	switch code {
	case codeSequenceEnd:
		ok = true
	case codeUserData, codeExtension:
		ok = !afterSlices
	}
	return
}

// marked reports whether the data of an element ends with the zero stuffing
// the Trim fixer writes behind what it kept where it removed something
// (see appendTrimmed). Broadcast streams do not end slices like that.
func marked(data []byte) (ok bool) {
	ok = len(data) >= trimStuffing && onlyZeros(data[len(data)-trimStuffing:])
	return
}

// spliced reports whether the slice part i of pic, whose syntax was checked,
// is the beginning of one row joined to the end of a later one. A loss of a
// multiple of 16 transport packets from the middle of a slice leaves no gap,
// and the bytes behind it can happen to complete the syntax of the slice up
// to the last macroblock of its row. What follows tells it: the slice of a
// row more than one below, which begins its row, or the header of another
// picture although the slice is not in the last row. The Trim fixer leaves
// the same pattern where it removed rows, which is why it marks the slice
// (see marked).
func (a *assessment) spliced(i int, pic *picture) (ok bool) {
	p := &a.parts[i]
	if len(pic.rows) == 0 || i+1 >= len(a.parts) || marked(p.data(a.unit.Payload)) {
		return
	}
	next := &a.parts[i+1]
	if next.segment != p.segment || next.start != p.end {
		return
	}
	switch {
	case next.isSlice():
		ok = next.row() > p.row()+1 && next.row() <= len(pic.rows) && next.checked && next.intact && next.firstColumn == 0
	case next.code == codePicture || next.code == codeGroup || next.code == codeSequence:
		ok = next.intact && p.row() != len(pic.rows)
	}
	return
}

// follows reports whether the slice part i continues the slice part in
// front of it without a break: the two are adjacent in the same run and in
// the same row or in consecutive rows.
func (a *assessment) follows(i int) (ok bool) {
	p, previous := &a.parts[i], &a.parts[i-1]
	ok = previous.isSlice() && previous.segment == p.segment && previous.end == p.start &&
		(previous.row() == p.row() || previous.row()+1 == p.row())
	return
}

// startsAt reports whether a part of the unit begins at offset.
func (a *assessment) startsAt(offset int) (ok bool) {
	for i := range a.parts {
		if a.parts[i].start == offset {
			ok = true
			return
		}
	}
	return
}

// judge decides which slices are intact, fills in the rows of the pictures
// and draws the conclusions for the unit.
func (a *assessment) judge(state *decodeState) {
	u := a.unit
	payload := u.Payload
	a.untouchable = state.legacy || state.unaligned
	for _, gap := range u.Gaps {
		if gap.Offset < len(payload) && !a.startsAt(gap.Offset) {
			a.stray = true
		}
	}
	a.damaged = u.HeaderLost || a.orphans || a.stray
	for index := range a.pictures {
		pic := &a.pictures[index]
		if pic.decodable && !pic.frame() {
			a.untouchable = true
		}
		checkRows := pic.frame() && pic.hasSequence
		if checkRows && !pic.sequence.addressable() {
			a.untouchable = true
			checkRows = false
		}
		if checkRows {
			pic.rows = make([]bool, pic.sequence.mbHeight)
		}
		// present tells which rows have a slice at all, and covered up to
		// which column the slices of a row reach so far (-1 if that cannot
		// be told, because a slice of the row was not checked).
		present := make([]bool, len(pic.rows))
		covered := make([]int, len(pic.rows))
		for i := pic.firstSlice; i < pic.last; i++ {
			p := &a.parts[i]
			if !p.isSlice() {
				continue
			}
			row := p.row()
			switch {
			case !pic.decodable:
				p.intact = false
			case p.checked:
				// Its syntax tells that it is complete, unless what
				// follows shows that it is made of two pieces.
				if a.spliced(i, pic) {
					p.intact = false
				}
			case i+1 < pic.last && a.parts[i+1].isSlice():
				// Followed by a slice of the same picture: it has to be in
				// the same row or in the next one.
				if next := a.parts[i+1].row(); next != row && next != row+1 {
					p.intact = false
				}
			case checkRows && row != len(pic.rows):
				// The picture ends here, but not in its last row.
				p.intact = false
			}
			if checkRows && row > len(pic.rows) {
				p.intact = false
			}
			if i > pic.firstSlice && !a.follows(i) && !sliceStartsRow(p.data(payload)) {
				// The first slice behind a break does not begin its row,
				// so the beginning of the row is missing.
				p.intact = false
			}
			if checkRows && row <= len(pic.rows) {
				if !present[row-1] {
					present[row-1] = true
					pic.rows[row-1] = true
				}
				switch {
				case !p.checked || covered[row-1] < 0:
					covered[row-1] = -1
				case p.intact && p.firstColumn != covered[row-1]:
					// Macroblocks are missing in front of the slice.
					p.intact = false
				case p.intact:
					covered[row-1] = p.lastColumn + 1
				}
				pic.rows[row-1] = pic.rows[row-1] && p.intact
			}
			if p.intact && pic.quantiserScaleCode == 0 {
				pic.quantiserScaleCode = p.data(payload)[0] >> 3
			}
		}
		for row := range pic.rows {
			// Every macroblock of a picture lies in a slice (the
			// restricted slice structure all profiles ask for), so a row
			// that ends early lost its end.
			if pic.rows[row] && covered[row] >= 0 && covered[row] != pic.sequence.mbWidth {
				pic.rows[row] = false
			}
		}
		for i := pic.firstSlice; checkRows && i < pic.last; i++ {
			// A row is replaced as a whole, so a broken slice takes the
			// other slices of its row with it.
			if p := &a.parts[i]; p.isSlice() && p.row() <= len(pic.rows) && !pic.rows[p.row()-1] {
				p.intact = false
			}
		}
		for _, ok := range pic.rows {
			if !ok {
				pic.missing++
			}
		}
		if !pic.decodable {
			// Without its headers nothing behind the picture start is of use.
			started := false
			for i := pic.first; i < pic.last; i++ {
				started = started || a.parts[i].code == codePicture
				if started {
					a.parts[i].intact = false
				}
			}
		}
		if !pic.decodable || pic.missing > 0 {
			a.damaged = true
		}
	}
	if !a.intact() {
		a.damaged = true
	}
}
