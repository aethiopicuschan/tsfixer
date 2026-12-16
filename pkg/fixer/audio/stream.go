package audio

import (
	"io"
	"math"
	"slices"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

const (
	// maxFillTicks is the longest hole in the audio timeline that is filled
	// with generated frames. It is the limit the video fixers use as well.
	// A longer hole is left as a hole in the time stamps and marked with
	// ts.Emitter.MarkLoss.
	maxFillTicks = types.MaxFillTicks
	// maxPendingUnits limits the number of PES packets held back while a
	// damaged region is not closed. A stream that stays undecodable for so
	// long is passed through untouched instead.
	maxPendingUnits = 2048
	// maxPendingBytes limits the elementary stream bytes held back.
	maxPendingBytes = 4 << 20
	// maxUnanchoredFrames limits the number of frames that may wait for a PES
	// packet with a PTS that places them on the timeline.
	maxUnanchoredFrames = 1024
	// maxPESPayload limits the payload of a generated PES packet.
	maxPESPayload = 32 << 10
	// crcTrustFrames is the number of frames in a row whose CRC must have
	// been explained before a frame that fails it counts as damaged.
	crcTrustFrames = 32
	// crcSampleFrames is the distance of the frames whose CRC is verified
	// where no loss was observed, to notice a stream that stops to fit, and
	// in a stream that does not fit, to notice that it starts to.
	crcSampleFrames = 16
)

// method tells how the place of damaged and lost frames is filled.
type method uint8

const (
	// methodSilence fills it with silent frames.
	methodSilence method = iota
	// methodRepeat replaces a single lost frame by a copy of the frame in
	// front of it and is the same as methodSilence otherwise.
	methodRepeat
	// methodFade is the same as methodSilence and lowers the volume of the
	// intact frames around it (see fader).
	methodFade
)

// conceal returns a reader that yields input with the damaged parts of every
// ADTS audio stream concealed by m.
func conceal(input io.Reader, m method) (output io.Reader) {
	output = ts.NewTransformer(input, ts.Config{
		Select: func(program ts.Program, stream ts.Stream) (handler ts.Handler) {
			handler = selectStream(stream, m)
			return
		},
	})
	return
}

// selectStream returns a new handler if stream is an ADTS audio stream, and
// nil otherwise.
func selectStream(stream ts.Stream, m method) (handler ts.Handler) {
	if stream.Type != ts.StreamTypeAACADTS {
		return
	}
	handler = newHandler(m)
	return
}

// pendingUnit is a PES packet that was received but not written yet.
type pendingUnit struct {
	unit *ts.Unit
	// start and end delimit the bytes of the unit in the elementary stream.
	start, end int64
	// dirty tells that the unit cannot be kept as it is.
	dirty bool
	// evidence tells that a loss was observed around the unit, even if not
	// on this PID.
	evidence bool
	// anchor is the PTS of the unit, or ts.NoTimestamp if it has none.
	anchor ts.Timestamp
	// started tells that the first frame starting in the unit was seen.
	started bool
}

// frame is an intact ADTS frame of the elementary stream.
type frame struct {
	// start and end delimit the frame in the elementary stream.
	start, end int64
	// pts is the presentation time, or ts.NoTimestamp while it is unknown.
	pts ts.Timestamp
	// config is the configuration a silent stand-in must have.
	config frameConfig
	// rate is the sampling rate in Hz.
	rate int64
	// timeBreak tells that the time stamps in front of the frame are not
	// comparable with its own.
	timeBreak bool
	// data holds a copy of the frame once it left the buffer.
	data []byte
	// final tells that the frame only marks the end of the timeline.
	final bool
}

// breakPoint is a position in the elementary stream at which bytes are missing.
type breakPoint struct {
	offset int64
	// hard tells that the loss sits inside a PES packet, so that the time
	// stamp of that packet says nothing about the frames behind the loss.
	hard bool
}

// handler conceals the damage of one ADTS elementary stream.
//
// The payloads of all PES packets are treated as one continuous elementary
// stream, because frames may straddle PES packets. The stream is parsed into
// frames; a frame is intact if all of its bytes arrived without a loss in
// between and it is followed by the syncword of the next frame (or by a loss
// at its very end). Next to an observed loss a frame must also fit its CRC,
// as far as that can be told without decoding it (see corrupt). Apart from
// that the content of a frame is not checked: bytes that were altered
// without a packet being lost, and that leave the frame lengths alone, pass.
//
// A PES packet all of whose bytes belong to intact frames is kept untouched.
// Consecutive packets that are not form a region, which is written anew:
// the intact frames it holds, with every hole in the timeline filled by
// generated frames, cut into PES packets like the stream does it itself.
//
// The place of a frame on the timeline comes from the PTS of the PES packets
// (see accept); missing frames are counted from it, never from the number of
// lost transport packets. Frames that arrive a second time, because a
// recorder wrote a stretch of the stream twice, are removed. A hole longer
// than maxFillTicks, a hole across a signaled discontinuity and a jump of
// the time stamps that no loss explains are not filled. Whatever cannot be
// understood (no ADTS frames, several raw data blocks per frame, a channel
// layout no silent frame is known for) is passed through untouched.
//
// A loss is only ever concluded from what was observed: a gap, a unit of the
// wrong size, a broken chain of frames, or a loss on another PID at that
// time. Time stamps alone prove nothing, not even together with the PCR,
// because a stream that was cut and joined looks the same. The price is
// that a loss of a multiple of 16 packets which hits whole PES packets, or
// leaves the frames chained, and shows on no other PID stays as it is: a
// hole in the time stamps. The more streams a pass over the transport
// stream selects, the less likely that is, since a loss on a PID that no
// handler takes care of can pass for a legal duplicate packet.
type handler struct {
	// repeat selects the copy of the previous frame for single lost frames.
	repeat bool
	// fader lowers the volume around holes, or is nil if it is not to change.
	fader *fader

	// buf holds the elementary stream from offset base on.
	buf  []byte
	base int64
	// breaks lists the losses behind pos in ascending order.
	breaks []breakPoint
	// timeBreaks lists the offsets behind pos at which the time base may change.
	timeBreaks []int64
	// units lists the PES packets that are not written yet.
	units []*pendingUnit
	// frames lists the intact frames that end behind the first unit.
	frames []frame
	// previous is the last intact frame in front of frames.
	previous    frame
	hasPrevious bool

	// pos is the offset the parser has reached.
	pos int64
	// synced tells that a header is expected at pos.
	synced bool
	// alive tells that the frames in front of pos chain up to pos.
	alive bool
	// chain is the header of the frame the current chain started with.
	chain adtsHeader
	// unconfirmed tells that the last frame still waits for the syncword behind it.
	unconfirmed bool
	// lenient tells that no frame was found yet, so nothing counts as damage.
	lenient bool
	// lenientEnd is the offset of the first frame ever found.
	lenientEnd int64
	// lastHard is the offset of the last hard break the parser passed, or -1.
	lastHard int64
	// eos is the end of the elementary stream once it is known, or -1.
	eos int64

	// anchorPTS is the PTS of the frame the timeline is counted from, or
	// ts.NoTimestamp while the time of the frame at pos is unknown.
	anchorPTS ts.Timestamp
	// anchorFrames is the number of frames from that frame up to pos.
	anchorFrames int64
	// anchorRate is the sampling rate of those frames.
	anchorRate int64
	// unanchored is the index of the first frame without a PTS, or -1.
	unanchored int
	// checkpoint is the index of the last frame whose PTS was taken from or
	// confirmed by a PES packet, or -1.
	checkpoint int
	// anchored tells that a frame took its PTS from a PES packet before.
	anchored bool
	// pendingBreak tells that the next frame starts a new time base.
	pendingBreak bool
	// duplicate is the PTS of the last frame in front of a loss while the
	// frames behind it repeat what was received already, else ts.NoTimestamp.
	duplicate ts.Timestamp

	// rawHeader and header are the PES header of the last kept unit.
	rawHeader []byte
	header    ts.PESHeader
	// aligned tells that PES packets start with a frame.
	aligned bool
	// perPES is the number of frames starting in a PES packet.
	perPES int
	// pesSize is the payload size of a PES packet.
	pesSize int
	// lastEvidence tells that the previous unit was damaged or carried a suspect.
	lastEvidence bool
	// verified is the number of frames in a row whose CRC was explained, up
	// to crcTrustFrames.
	verified int
	// unchecked is the number of frames since the last one whose CRC was verified.
	unchecked int
}

// newHandler creates the handler of one elementary stream.
func newHandler(m method) (h *handler) {
	h = &handler{repeat: m == methodRepeat, aligned: true, perPES: 1}
	if m == methodFade {
		h.fader = newFader()
	}
	h.reset()
	return
}

// reset forgets the elementary stream seen so far.
func (h *handler) reset() {
	end := h.end()
	h.buf, h.base, h.pos = h.buf[:0], end, end
	h.breaks, h.timeBreaks, h.units, h.frames = nil, nil, nil, nil
	h.hasPrevious = false
	h.synced, h.alive, h.unconfirmed, h.pendingBreak, h.anchored = false, false, false, false, false
	h.lenient, h.lenientEnd = true, math.MaxInt64
	h.lastHard, h.eos, h.unanchored, h.checkpoint = -1, -1, -1, -1
	h.anchorPTS, h.duplicate = ts.NoTimestamp, ts.NoTimestamp
	h.lastEvidence = false
	h.verified, h.unchecked = 0, 0
}

// end returns the offset behind the last buffered byte.
func (h *handler) end() (offset int64) {
	offset = h.base + int64(len(h.buf))
	return
}

// bytes returns the buffered bytes from offset from up to offset to.
func (h *handler) bytes(from int64, to int64) (data []byte) {
	data = h.buf[from-h.base : to-h.base]
	return
}

// Unit implements ts.Handler.
func (h *handler) Unit(u *ts.Unit, e *ts.Emitter) (err error) {
	if u.Continuation || u.Closed == ts.CloseSplit {
		// The pieces of a PES packet that was cut pass through untouched.
		if err = h.finish(e); err != nil {
			return
		}
		err = e.Keep(u)
		return
	}
	h.add(u)
	h.parse()
	if err = h.emit(e, false); err != nil {
		return
	}
	waiting := h.unanchored >= 0 && len(h.frames)-h.unanchored > maxUnanchoredFrames
	if waiting || len(h.units) > maxPendingUnits || len(h.buf) > maxPendingBytes {
		err = h.abandon(e)
	}
	return
}

// Flush implements ts.Handler.
func (h *handler) Flush(e *ts.Emitter, reason ts.FlushReason) (err error) {
	err = h.finish(e)
	return
}

// finish writes everything that is held back as if the stream ended here.
func (h *handler) finish(e *ts.Emitter) (err error) {
	h.eos = h.end()
	h.breaks = append(h.breaks, breakPoint{offset: h.eos})
	h.parse()
	if err = h.emit(e, true); err == nil && h.fader != nil {
		err = h.fader.emit(e, true)
	}
	h.reset()
	return
}

// abandon keeps everything that is held back untouched.
func (h *handler) abandon(e *ts.Emitter) (err error) {
	err = h.passThrough(e, h.units)
	h.reset()
	return
}

// passThrough keeps units untouched without looking at what they hold.
func (h *handler) passThrough(e *ts.Emitter, units []*pendingUnit) (err error) {
	if h.fader != nil {
		if err = h.fader.emit(e, true); err != nil {
			return
		}
	}
	for _, pu := range units {
		if err = e.Keep(pu.unit); err != nil {
			return
		}
	}
	return
}

// add appends the payload of u to the elementary stream.
func (h *handler) add(u *ts.Unit) {
	pu := &pendingUnit{unit: u, start: h.end(), dirty: u.Damaged(), anchor: ts.NoTimestamp}
	// The bytes in front of the first gap of a unit without a PES header
	// include the remains of that header and are left out.
	skip := 0
	if u.HeaderLost {
		skip = len(u.Payload)
		if len(u.Gaps) > 0 {
			skip = u.Gaps[0].Offset
		}
		h.breaks = append(h.breaks, breakPoint{offset: pu.start, hard: true})
	} else {
		pu.anchor = u.Header.PTS
		if h.rawHeader == nil {
			h.rawHeader, h.header = u.RawHeader, u.Header
		}
	}
	if len(u.Gaps) == 0 && (u.Truncated() || u.Overrun()) {
		// A unit of the wrong size in which no loss was seen lost a multiple
		// of 16 packets, and with them maybe the start of another PES
		// packet whose rest it now holds. Nothing tells where, and a frame
		// that was cut there can be completed by the bytes behind the loss
		// or by the frame the next unit starts with. So none of its bytes
		// is used; its PTS still tells that a frame belongs here.
		skip = len(u.Payload)
		h.breaks = append(h.breaks, breakPoint{offset: pu.start})
	}
	for _, gap := range u.Gaps {
		if gap.Offset < skip || (u.HeaderLost && gap.Offset == skip) {
			continue
		}
		// A loss behind the last byte says nothing about the bytes of the
		// next unit, which starts with a PES header of its own.
		hard := gap.Offset < len(u.Payload)
		h.breaks = append(h.breaks, breakPoint{offset: pu.start + int64(gap.Offset-skip), hard: hard})
	}
	h.buf = append(h.buf, u.Payload[skip:]...)
	pu.end = h.end()
	pu.evidence = len(u.Suspects) > 0 || h.lastEvidence || u.GapBefore()
	h.lastEvidence = len(u.Suspects) > 0 || u.Damaged()
	if pu.evidence && !pu.dirty {
		// Recorders also write single packets twice around a drop. Such a
		// duplicate is legal in a transport stream, but many demultiplexers
		// do not drop it and decode a frame with repeated bytes. A unit that
		// occupies more packets than its PES packet needs is written anew,
		// which leaves the duplicate out.
		need := ts.PacketCount(ts.PES{RawHeader: u.RawHeader, Payload: u.Payload, RandomAccess: u.RandomAccess})
		pu.dirty = need > 0 && u.Packets() > need
	}
	if u.Discontinuity || u.PCRDiscontinuity {
		h.timeBreaks = append(h.timeBreaks, pu.start)
	}
	h.units = append(h.units, pu)
}

// parse advances the parser as far as the buffered bytes allow.
func (h *handler) parse() {
	for {
		limit, atBreak := h.end(), false
		if len(h.breaks) > 0 {
			limit, atBreak = h.breaks[0].offset, true
		} else if h.eos >= 0 {
			return
		}
		if !h.synced {
			if !h.search(limit, atBreak) {
				return
			}
			continue
		}
		avail := int(limit - h.pos)
		if !atBreak && avail < adtsHeaderSize {
			return
		}
		if avail == 0 {
			// The last frame ends exactly where bytes are missing.
			h.unconfirmed = false
			h.cross()
			continue
		}
		data := h.bytes(h.pos, limit)
		if !isADTSSync(data) {
			h.chainBreak()
			continue
		}
		h.unconfirmed = false
		if avail < adtsHeaderSize {
			h.truncated(limit)
			continue
		}
		header, ok := parseADTSHeader(data)
		if !ok || !header.sameStream(h.chain) {
			// Garbage, or a new configuration, which has to prove itself.
			h.synced = false
			continue
		}
		if avail < header.length {
			if !atBreak {
				return
			}
			h.truncated(limit)
			continue
		}
		if h.corrupt(header) {
			// The frame chains but its content is not what was sent, as
			// after a splice of two frames; the stream is searched anew
			// right behind its syncword.
			h.endChain(true)
			h.synced = false
			h.discard(h.pos, h.pos+1, false)
			h.pos++
			continue
		}
		h.unconfirmed = h.accept(header)
	}
}

// corrupt reports whether the complete frame at pos with the given header
// has to be taken for damaged because its CRC does not fit.
//
// The CRC is only believed where it matters and where it is safe: next to an
// observed loss, and in a stream whose frames were explained by their CRC so
// far (see crcExplained for what that is worth). A stream whose CRC is not
// understood is thereby never touched for it, and neither is any frame of a
// stream without a loss.
func (h *handler) corrupt(header adtsHeader) (damaged bool) {
	end := h.pos + int64(header.length)
	evidence := false
	for _, pu := range slices.Backward(h.units) {
		if pu.end <= h.pos {
			break
		}
		evidence = evidence || pu.start < end && (pu.evidence || pu.dirty)
	}
	// Trying every position is costly, so it is done for every frame only
	// while the stream earns its trust and, once it has it, next to a loss.
	trusted := h.verified >= crcTrustFrames
	h.unchecked++
	if h.unchecked < crcSampleFrames && (h.verified == 0 || trusted && !evidence) {
		return
	}
	h.unchecked = 0
	explained, known := crcExplained(h.bytes(h.pos, end), header)
	switch {
	case !known:
		h.verified = 0
	case explained:
		h.verified = min(h.verified+1, crcTrustFrames)
	case evidence && trusted:
		damaged = true
		// The PTS of the PES packet belongs to this frame or to one that
		// is lost, not to the frame behind it.
		h.lastHard = h.pos
	default:
		h.verified = 0
	}
	return
}

// search looks for a frame from pos on. A frame is only accepted if the
// header of the next frame follows it and describes the same kind of stream.
// more is false if more bytes are needed.
func (h *handler) search(limit int64, atBreak bool) (more bool) {
	from := h.pos
	var header adtsHeader
	found, wait, last := false, false, false
	for {
		avail := int(limit - h.pos)
		if avail < adtsHeaderSize {
			if atBreak {
				h.pos = limit
			} else {
				wait = true
			}
			break
		}
		data := h.bytes(h.pos, limit)
		var ok bool
		if header, ok = parseADTSHeader(data); ok {
			switch {
			case avail >= header.length+adtsHeaderSize:
				next, nextOK := parseADTSHeader(data[header.length:])
				found = nextOK && next.sameStream(header) && !h.corrupt(header)
			case !atBreak:
				wait = true
			case limit == h.eos && !h.lenient && header.sameStream(h.chain) && avail <= header.length && h.startsUnit():
				// The last frame of the stream has no frame behind it that
				// could confirm it, and it may be cut by the end of the
				// stream. A header of the stream as it was known before is
				// taken at its word if it stands where a PES packet with a
				// PTS says that a frame starts.
				found, last = avail == header.length && !h.corrupt(header), true
			}
		}
		if found || wait || last {
			break
		}
		h.pos++
	}
	if h.pos > from {
		// Bytes that belong to no frame end the chain.
		if h.alive {
			h.lastHard = from
			h.endChain(true)
		}
		h.discard(from, h.pos, false)
	}
	switch {
	case found:
		if h.lenient {
			h.lenient, h.lenientEnd = false, h.pos
		}
		h.synced, h.alive, h.chain = true, true, header
		h.unconfirmed = h.accept(header)
		more = true
	case last:
		h.truncated(limit)
		more = true
	case !wait:
		h.cross()
		more = true
	}
	return
}

// truncated drops the incomplete frame between pos and the break at limit.
func (h *handler) truncated(limit int64) {
	h.discard(h.pos, limit, true)
	h.pos = limit
	h.cross()
}

// cross passes the break at pos.
func (h *handler) cross() {
	b := h.breaks[0]
	h.breaks = h.breaks[1:]
	if b.hard {
		h.lastHard = b.offset
	}
	// At the end of the stream nothing is missing behind the frames that
	// wait for a time stamp. Those that wait since a loss are dropped all
	// the same, so that the hole they sit in is filled as far as it is
	// known (see tail); those that wait since a change of the time base
	// are no damage and stay.
	drop := len(h.breaks) > 0 || h.eos < 0
	if h.unanchored >= 0 && !h.frames[h.unanchored].timeBreak {
		drop = true
	}
	h.endChain(drop)
	h.synced = false
}

// chainBreak handles bytes at pos that are not the syncword the last frame
// promised: that frame is damaged, and the search goes on right behind its
// own syncword.
func (h *handler) chainBreak() {
	h.lastHard = h.pos
	if h.unconfirmed {
		last := len(h.frames) - 1
		h.pos = h.frames[last].start + 1
		h.drop(last)
		h.unconfirmed = false
	}
	h.endChain(true)
	h.synced = false
}

// endChain ends the current chain of frames. Frames that did not get a time
// stamp cannot be placed on the timeline any more. If drop is set they are
// dropped, so that the frames generated for the hole between their
// neighbors take their place; in a stream that never showed a usable PTS
// nothing would be generated, so there they stay.
func (h *handler) endChain(drop bool) {
	if h.unanchored >= 0 && drop && h.anchored {
		h.drop(h.unanchored)
	}
	h.unanchored = -1
	h.alive = false
	h.anchorPTS, h.duplicate = ts.NoTimestamp, ts.NoTimestamp
}

// drop removes the frames from index on.
func (h *handler) drop(index int) {
	for i := index; i < len(h.frames); i++ {
		if h.frames[i].timeBreak {
			h.pendingBreak = true
		}
	}
	h.discard(h.frames[index].start, h.frames[len(h.frames)-1].end, false)
	h.frames = h.frames[:index]
	if h.unanchored >= index {
		h.unanchored = -1
	}
	if h.checkpoint >= index {
		h.checkpoint = -1
	}
}

// discard marks the bytes from offset from up to offset to as belonging to
// no intact frame. partial tells that they are the start of a frame that is
// cut by a break, which is no damage at the end of the stream.
func (h *handler) discard(from int64, to int64, partial bool) {
	if from >= to || h.lenient || (partial && to == h.eos) {
		return
	}
	for _, pu := range h.units {
		if pu.start < to && pu.end > from {
			pu.dirty = true
		}
	}
}

// startsUnit reports whether pos is the start of a PES packet with a PTS.
func (h *handler) startsUnit() (ok bool) {
	pu := h.unitAt(h.pos)
	ok = pu != nil && pu.start == h.pos && pu.anchor.Valid()
	return
}

// unitAt returns the pending unit that holds the byte at offset, or nil.
func (h *handler) unitAt(offset int64) (pu *pendingUnit) {
	for _, unit := range slices.Backward(h.units) {
		if unit.start <= offset {
			if offset < unit.end {
				pu = unit
			}
			return
		}
	}
	return
}

// expected returns the PTS of the frame at pos, or ts.NoTimestamp.
func (h *handler) expected() (pts ts.Timestamp) {
	pts = ts.NoTimestamp
	if h.anchorPTS.Valid() {
		pts = h.anchorPTS.Add(frameTicks(h.anchorFrames, h.anchorRate))
	}
	return
}

// accept takes the frame at pos with the given header into the list of
// intact frames and places it on the timeline.
//
// The PTS of a PES packet belongs to the first frame that starts in it. It
// is only trusted if no byte is missing between the start of the packet and
// that frame, because a frame start may be among the missing bytes. kept is
// false if the frame turned out to repeat one that was received before.
func (h *handler) accept(header adtsHeader) (kept bool) {
	f := frame{start: h.pos, end: h.pos + int64(header.length), pts: ts.NoTimestamp, rate: header.samplingRate()}
	first := h.bytes(f.start, f.end)[header.headerSize()]
	f.config = frameConfig{fixed: header.fixed, fullness: header.fullness, first: first>>5<<4 | first>>1&0x0F}
	h.pos = f.end
	for len(h.timeBreaks) > 0 && h.timeBreaks[0] <= f.start {
		h.timeBreaks = h.timeBreaks[1:]
		h.pendingBreak = true
	}
	anchor := ts.NoTimestamp
	var owner *pendingUnit
	if pu := h.unitAt(f.start); pu != nil && !pu.started {
		pu.started = true
		if h.lastHard < pu.start {
			owner, anchor = pu, pu.anchor
		}
	}
	h.anchored = h.anchored || anchor.Valid()
	expected := h.expected()
	slot := frameTicks(1, f.rate)
	settle := false
	switch {
	case h.pendingBreak:
		// The frames that still wait for a time stamp belong to the old
		// time base and will never get one.
		if h.unanchored >= 0 {
			h.drop(h.unanchored)
		}
		h.pendingBreak = false
		f.timeBreak = true
		f.pts = anchor
		h.duplicate = ts.NoTimestamp
	case anchor.Valid() && expected.Valid():
		f.pts = anchor
		diff := anchor.Sub(expected)
		switch {
		case diff >= -slot/4 && diff <= slot/4:
		case diff > 0 && diff <= maxFillTicks && owner.evidence:
			// Whole PES packets vanished without a trace on this PID, while
			// a loss was seen right here on another PID or in the unit in
			// front. The frames are generated in front of this one. Without
			// such a sign the jump is taken for what the stream says, a
			// change of its time base, and nothing is touched: the clock
			// reference going ahead as well does not tell the two apart.
			owner.dirty = true
			// The bytes vanished somewhere behind the last PES packet whose
			// PTS was as expected. A frame that was cut there may have been
			// completed by the bytes of a later frame and still look intact,
			// so no frame from that point on is trusted. The units of these
			// frames are still held back for this (see frontier).
			if h.checkpoint >= 0 {
				h.drop(h.checkpoint)
			} else if len(h.frames) > 0 {
				h.drop(0)
			}
		default:
			f.timeBreak = true
			h.duplicate = ts.NoTimestamp
		}
	case anchor.Valid():
		f.pts = anchor
		settle = true
	default:
		f.pts = expected
	}
	if f.pts.Valid() {
		if f.pts != expected || f.rate != h.anchorRate {
			h.anchorPTS, h.anchorFrames, h.anchorRate = f.pts, 0, f.rate
		}
		h.anchorFrames++
	} else {
		h.anchorPTS = ts.NoTimestamp
		if h.unanchored < 0 {
			h.unanchored = len(h.frames)
		}
	}
	h.frames = append(h.frames, f)
	index := len(h.frames) - 1
	if anchor.Valid() {
		h.checkpoint = index
	}
	if settle {
		index = h.settle(index)
	}
	h.deduplicate(index)
	kept = len(h.frames) > 0 && h.frames[len(h.frames)-1].start == f.start
	return
}

// settle gives the frames that waited for the PTS of the frame at index
// their time stamps, counting backwards, and returns the index of the first
// of them. If they follow a loss, it arms the detection of repeated frames.
func (h *handler) settle(index int) (first int) {
	first = index
	if h.unanchored >= 0 {
		first = h.unanchored
		h.unanchored = -1
	}
	f := &h.frames[index]
	for i := first; i < index; i++ {
		h.frames[i].pts = f.pts.Add(frameTicks(int64(i-index), f.rate))
	}
	if h.frames[first].timeBreak {
		return
	}
	switch {
	case first > 0:
		h.duplicate = h.frames[first-1].pts
	case h.hasPrevious:
		h.duplicate = h.previous.pts
	}
	return
}

// deduplicate removes the frames from index on that do not lie behind the
// last frame in front of the loss they follow. Recorders are known to write
// a stretch of the stream twice around a drop; such a repetition would make
// the timeline run backwards.
func (h *handler) deduplicate(index int) {
	for h.duplicate.Valid() && index < len(h.frames) {
		f := &h.frames[index]
		slot := frameTicks(1, f.rate)
		diff := f.pts.Sub(h.duplicate)
		if diff >= slot-slot/4 {
			h.duplicate = ts.NoTimestamp
			return
		}
		if diff < -maxFillTicks {
			// Too far back for a repetition: the time base changed.
			f.timeBreak = true
			h.duplicate = ts.NoTimestamp
			return
		}
		h.discard(f.start, f.end, false)
		h.frames = append(h.frames[:index], h.frames[index+1:]...)
		if h.checkpoint >= index {
			h.checkpoint--
		}
	}
}

// frontier returns the offset up to which the fate of every byte is settled.
func (h *handler) frontier() (offset int64) {
	offset = h.pos
	if h.unconfirmed {
		offset = h.frames[len(h.frames)-1].start
	}
	if h.unanchored >= 0 {
		offset = min(offset, h.frames[h.unanchored].start)
	}
	// The frames behind the last PES packet whose PTS was confirmed are
	// distrusted if the next PTS shows that packets vanished unseen in
	// between (see accept), so the units they lie in wait for that PTS.
	if h.checkpoint >= 0 {
		offset = min(offset, h.frames[h.checkpoint].start)
	}
	return
}

// emit writes the units whose bytes are settled, or all units if all is
// set. Clean units are kept; a run of dirty units is rewritten as soon as the
// clean unit behind it is known.
func (h *handler) emit(e *ts.Emitter, all bool) (err error) {
	frontier := h.frontier()
	region := 0
	for region < len(h.units) {
		pu := h.units[region]
		if !all && pu.end > frontier {
			return
		}
		if pu.dirty && pu.end > h.lenientEnd {
			region++
			continue
		}
		if region > 0 {
			if err = h.rewrite(e, h.units[:region], true); err != nil {
				return
			}
		}
		h.observe(pu)
		if err = h.keep(e, pu); err != nil {
			return
		}
		h.release(region + 1)
		region = 0
	}
	if all && region > 0 {
		if err = h.rewrite(e, h.units[:region], false); err != nil {
			return
		}
		h.release(region)
	}
	return
}

// keep writes a unit that stays as it is.
func (h *handler) keep(e *ts.Emitter, pu *pendingUnit) (err error) {
	if h.fader == nil {
		err = e.Keep(pu.unit)
		return
	}
	offset := h.fader.end() - pu.start
	h.fader.keep(pu.unit)
	for i := range h.frames {
		if f := &h.frames[i]; f.start >= pu.start && f.start < pu.end {
			h.fader.frame(f.start + offset)
		}
	}
	err = h.fader.emit(e, false)
	return
}

// observe learns the PES layout of the stream from a unit that is kept.
func (h *handler) observe(pu *pendingUnit) {
	if pu.unit.HeaderLost {
		return
	}
	starts, aligned, overlap := 0, false, false
	for i := range h.frames {
		f := &h.frames[i]
		if f.start >= pu.end {
			break
		}
		overlap = overlap || f.end > pu.start
		if f.start >= pu.start {
			starts++
			aligned = aligned || f.start == pu.start
		}
	}
	if !overlap {
		return
	}
	// A stream that cuts its PES packets regardless of the frames starts one
	// with a frame now and then, which does not make it aligned.
	h.aligned = h.aligned && aligned
	h.perPES, h.pesSize = max(starts, 1), max(h.pesSize, len(pu.unit.Payload))
	h.rawHeader, h.header = pu.unit.RawHeader, pu.unit.Header
}

// release forgets the first n units and the bytes only they needed.
func (h *handler) release(n int) {
	h.units = append(h.units[:0], h.units[n:]...)
	keep := h.end()
	if len(h.units) > 0 {
		keep = h.units[0].start
	}
	n = 0
	for n < len(h.frames) && h.frames[n].end <= keep {
		n++
	}
	if n > 0 {
		data := h.previous.data[:0]
		h.previous = h.frames[n-1]
		h.previous.data = append(data, h.bytes(h.previous.start, h.previous.end)...)
		h.hasPrevious = true
		h.frames = append(h.frames[:0], h.frames[n:]...)
		if h.unanchored >= 0 {
			h.unanchored -= n
		}
		h.checkpoint = max(h.checkpoint-n, -1)
	}
	if len(h.frames) > 0 {
		keep = min(keep, h.frames[0].start)
	}
	keep = min(keep, h.pos)
	h.buf = h.buf[keep-h.base:]
	h.base = keep
}

// mark is the start of a frame in the elementary stream of a region.
type mark struct {
	offset int
	pts    ts.Timestamp
	// silent tells that the frame was generated.
	silent bool
}

// origin tells that the bytes of a region from offset on were copied from
// the elementary stream at source.
type origin struct {
	offset int
	length int
	source int64
}

// region is the new elementary stream of a run of dirty units.
type region struct {
	data    []byte
	marks   []mark
	origins []origin
	// holes lists the offsets at which a hole in the timeline was left open.
	holes []int
}

// rewrite replaces a run of dirty units by the intact frames they hold and
// the frames generated for the holes in their timeline. closed tells that a
// clean unit follows, so that the hole in front of it can be measured. If a
// frame cannot be generated the units are kept untouched.
func (h *handler) rewrite(e *ts.Emitter, units []*pendingUnit, closed bool) (err error) {
	r, ok := h.plan(units[0].start, units[len(units)-1].end, closed)
	var packets []ts.PES
	if ok {
		packets, ok = h.packetize(&r, units)
	}
	if !ok {
		err = h.passThrough(e, units)
		return
	}
	if h.fader != nil {
		h.fader.mark(&r)
	}
	for i, pu := range units {
		// Every unit takes the PES packets that fit into its own transport
		// packets; the last one takes the rest.
		n := len(packets)
		if i < len(units)-1 {
			n = 0
			for n < len(packets) && ts.PacketCount(packets[:n+1]...) <= pu.unit.Packets() {
				n++
			}
		}
		if h.fader != nil {
			h.fader.replace(pu.unit, packets[:n])
		} else if err = e.Replace(pu.unit, packets[:n]...); err != nil {
			return
		}
		packets = packets[n:]
	}
	switch {
	case h.fader != nil:
		if len(r.holes) > 0 {
			h.fader.markLoss()
		}
		err = h.fader.emit(e, false)
	case len(r.holes) > 0:
		e.MarkLoss()
	}
	return
}

// plan builds the elementary stream that replaces the bytes from offset lo
// up to offset hi.
func (h *handler) plan(lo int64, hi int64, closed bool) (r region, ok bool) {
	previous, hasPrevious := h.previous, h.hasPrevious
	for i := range h.frames {
		f := h.frames[i]
		if f.start >= hi {
			if closed {
				ok = h.fill(&r, previous, hasPrevious, f)
				return
			}
			break
		}
		f.data = h.bytes(f.start, f.end)
		if f.start >= lo {
			if !h.fill(&r, previous, hasPrevious, f) {
				return
			}
			r.marks = append(r.marks, mark{offset: len(r.data), pts: f.pts})
		}
		// A frame that straddles the edge of the region continues in a unit
		// that is kept, so only its part inside the region is written.
		from, to := max(f.start, lo), min(f.end, hi)
		r.origins = append(r.origins, origin{offset: len(r.data), length: int(to - from), source: from})
		r.data = append(r.data, h.bytes(from, to)...)
		previous, hasPrevious = f, true
	}
	ok = true
	if next, found := h.tail(lo, hi, previous, hasPrevious); found {
		ok = h.fill(&r, previous, hasPrevious, next)
	}
	return
}

// tail looks for the place on the timeline up to which frames are missing
// behind previous, the last intact frame, when the stream ends before
// another frame follows the region from offset lo up to offset hi. It is
// told by the PES packets that arrived without a frame: every PES packet of
// the region with a PTS stands for a frame at that time, and a PES packet
// behind the region, which holds the start of the frame the stream ends in,
// is kept. next is a stand-in for the frame behind the missing ones.
func (h *handler) tail(lo int64, hi int64, previous frame, hasPrevious bool) (next frame, found bool) {
	if h.eos < 0 || !hasPrevious || !previous.pts.Valid() || h.pendingBreak {
		return
	}
	slot := frameTicks(1, previous.rate)
	span := int64(0)
	for _, pu := range h.units {
		if pu.start < lo || pu.start < previous.end || !pu.anchor.Valid() {
			continue
		}
		if len(h.timeBreaks) > 0 && pu.start >= h.timeBreaks[0] {
			break
		}
		distance := pu.anchor.Sub(previous.pts)
		if pu.start >= hi {
			span = max(span, distance)
			break
		}
		span = max(span, distance+slot)
	}
	if span <= slot {
		return
	}
	next = frame{pts: previous.pts.Add(span), rate: previous.rate, config: previous.config, final: true}
	found = true
	return
}

// fill appends the frames that are missing between previous and next. ok is
// false if they cannot be generated.
func (h *handler) fill(r *region, previous frame, hasPrevious bool, next frame) (ok bool) {
	ok = true
	if !hasPrevious || next.timeBreak || !previous.pts.Valid() || !next.pts.Valid() {
		return
	}
	slot := frameTicks(1, next.rate)
	delta := next.pts.Sub(previous.pts)
	missing := (delta+slot/4)/slot - 1
	if missing <= 0 {
		return
	}
	if missing*slot > maxFillTicks {
		r.holes = append(r.holes, len(r.data))
		return
	}
	if h.repeat && missing == 1 && len(previous.data) > 0 && !next.final {
		r.marks = append(r.marks, mark{offset: len(r.data), pts: previous.pts.Add(slot)})
		r.data = append(r.data, previous.data...)
		return
	}
	// The generated frames take the configuration the stream has when it
	// resumes, so that a change of configuration happens only once.
	silent, ok := silentFrame(next.config)
	if !ok {
		silent, ok = silentFrame(previous.config)
	}
	if !ok {
		return
	}
	for i := int64(1); i <= missing; i++ {
		r.marks = append(r.marks, mark{offset: len(r.data), pts: previous.pts.Add(frameTicks(i, next.rate)), silent: true})
		r.data = append(r.data, silent...)
	}
	return
}

// packetize cuts the elementary stream of a region into PES packets the way
// the stream does it itself: with a fixed number of frames per packet if its
// packets start with a frame, with a fixed payload size otherwise. The PTS
// of a packet is that of the first frame starting in it. ok is false if no
// PES header is known.
func (h *handler) packetize(r *region, units []*pendingUnit) (packets []ts.PES, ok bool) {
	ok = h.rawHeader != nil
	if !ok || len(r.data) == 0 {
		return
	}
	cuts := []int{0}
	if h.aligned || h.pesSize <= 0 {
		count := 0
		for _, m := range r.marks {
			last := cuts[len(cuts)-1]
			if m.offset > last && (count >= h.perPES || m.offset-last >= maxPESPayload) {
				cuts = append(cuts, m.offset)
				count = 0
			}
			count++
		}
	} else {
		size := min(h.pesSize, maxPESPayload)
		for offset := size; offset < len(r.data); offset += size {
			cuts = append(cuts, offset)
		}
		// A short rest in which no frame starts would make a PES packet
		// without a PTS; it goes into the packet in front of it.
		if last := cuts[len(cuts)-1]; last > 0 && (len(r.marks) == 0 || r.marks[len(r.marks)-1].offset < last) {
			cuts = cuts[:len(cuts)-1]
		}
	}
	cuts = append(cuts, len(r.data))
	marks, origins := r.marks, r.origins
	for i := 0; i+1 < len(cuts); i++ {
		from, to := cuts[i], cuts[i+1]
		for len(marks) > 0 && marks[0].offset < from {
			marks = marks[1:]
		}
		pts, starts := ts.NoTimestamp, false
		if len(marks) > 0 && marks[0].offset < to {
			pts, starts = marks[0].pts, marks[0].offset == from
		}
		for len(origins) > 0 && origins[0].offset+origins[0].length <= from {
			origins = origins[1:]
		}
		source := int64(-1)
		if len(origins) > 0 && origins[0].offset <= from {
			source = origins[0].source + int64(from-origins[0].offset)
		}
		packets = append(packets, ts.PES{Payload: r.data[from:to]})
		h.writeHeader(&packets[len(packets)-1], pts, starts, source, units)
	}
	return
}

// writeHeader sets the PES header of p. A packet that starts where a unit of
// the region started and has the same PTS gets the header of that unit back;
// any other gets the header of the last kept unit with its own PTS.
func (h *handler) writeHeader(p *ts.PES, pts ts.Timestamp, starts bool, source int64, units []*pendingUnit) {
	for _, pu := range units {
		if u := pu.unit; pu.start == source && pu.end > pu.start && !u.HeaderLost && u.RawHeader != nil && u.Header.PTS == pts {
			p.RawHeader, p.RandomAccess = u.RawHeader, u.RandomAccess
			return
		}
	}
	// A header that carries a PTS and nothing else is copied with all its
	// flags and stuffing bytes.
	if raw := h.rawHeader; pts.Valid() && len(raw) >= 14 && raw[7] == 0x80 {
		raw = append([]byte{}, raw...)
		if !starts {
			raw[6] &^= 0x04 // data_alignment_indicator
		}
		v := int64(pts)
		raw[9] = 0x21 | byte(v>>30&0x07)<<1
		raw[10] = byte(v >> 22)
		raw[11] = byte(v>>15&0x7F)<<1 | 0x01
		raw[12] = byte(v >> 7)
		raw[13] = byte(v&0x7F)<<1 | 0x01
		p.RawHeader = raw
		return
	}
	p.Header = h.header
	p.Header.PTS, p.Header.DTS = pts, ts.NoTimestamp
	p.Header.Unbounded = false
	p.Header.DataAlignment = p.Header.DataAlignment && starts
}
