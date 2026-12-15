package ts

import (
	"errors"
	"io"
	"slices"

	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

const (
	// DefaultMaxPendingPackets is the default lookahead limit (about 49 MiB).
	DefaultMaxPendingPackets = 1 << 18
	// DefaultMaxUnitBytes is the default unit size limit.
	DefaultMaxUnitBytes = 4 << 20
	// DefaultMaxIdlePackets is the default limit for a stalled stream (about 6 MiB).
	DefaultMaxIdlePackets = 1 << 15
	// outTarget is the number of output bytes produced per batch.
	outTarget = 64 << 10
)

// Kinds of PIDs that need special treatment.
const (
	kindOther uint8 = iota
	kindPSI
	kindSelected
	// kindRetired is a PID that is not selected any more but whose packets
	// still need the continuity_counter shift its handler left behind.
	kindRetired
)

// FlushReason tells a Handler why it has to emit the units it retains.
type FlushReason uint8

const (
	// FlushEndOfStream means the input ended. No unit follows.
	FlushEndOfStream FlushReason = iota
	// FlushReselect means the stream left the PMT or changed its
	// stream_type. No unit follows on this handler.
	FlushReselect
	// FlushPressure means the lookahead limit was reached or the stream
	// stalled. The handler must emit what it holds but should keep its
	// decoding state, because more units of the same stream follow.
	FlushPressure
)

// Handler conceals the units of one elementary stream.
type Handler interface {
	// Unit is called for every unit of the stream in stream order. The handler
	// answers through e; it may retain u and emit it during a later call
	// (lookahead), but units must be emitted in the order they were received,
	// each exactly once. A unit is delivered when the next one starts, so
	// the stream is always one unit ahead of the handler.
	Unit(u *Unit, e *Emitter) (err error)
	// Flush asks the handler to emit every unit it still retains. Units not
	// emitted when Flush returns are kept unchanged and count as emitted;
	// emitting them later is a harmless no-op (see Unit.Emitted).
	Flush(e *Emitter, reason FlushReason) (err error)
}

// HandlerFunc adapts a function without lookahead to a Handler.
type HandlerFunc func(u *Unit, e *Emitter) (err error)

// Unit calls f.
func (f HandlerFunc) Unit(u *Unit, e *Emitter) (err error) {
	err = f(u, e)
	return
}

// Flush does nothing because a HandlerFunc retains no units.
func (f HandlerFunc) Flush(e *Emitter, reason FlushReason) (err error) {
	return
}

// Config configures a Transformer.
type Config struct {
	// Select is called for every elementary stream that is not selected yet
	// whenever a PMT appears or changes. Returning a non-nil Handler selects
	// the stream for processing; returning nil lets it pass through
	// untouched. A stream that stays in the PMT with the same stream_type
	// keeps its handler. A PID listed by several programs is offered once,
	// with the first program in PAT order.
	Select func(program Program, stream Stream) (handler Handler)
	// OnLoss, if not nil, is called for every loss event on any PID.
	OnLoss func(loss Loss)
	// MaxPendingPackets limits the number of packets held back for lookahead.
	// Zero means DefaultMaxPendingPackets.
	MaxPendingPackets int
	// MaxUnitBytes limits the size of a single unit. Zero means DefaultMaxUnitBytes.
	MaxUnitBytes int
	// MaxIdlePackets limits how many packets may pass without a packet of a
	// selected PID before the units it holds back are released. Zero means
	// DefaultMaxIdlePackets.
	MaxIdlePackets int
}

// pcrState is the clock of one PCR PID.
type pcrState struct {
	value  PCR
	offset int64
	// discontinuities counts the packets with discontinuity_indicator.
	discontinuities uint64
}

// pidState is the processing state of one selected PID.
type pidState struct {
	pid     uint16
	pcrPID  uint16
	stream  Stream
	handler Handler
	emitter Emitter
	lastUse uint64 // packet count at the most recent packet of the PID

	// Input side.
	cc       ccState
	previous [PacketSize]byte // last packet with a payload
	hasPrev  bool
	open     *Unit  // unit being assembled, nil before the first PES start
	buf      []byte // PES bytes of the open unit
	// errorAt is len(buf) when a packet with a transport error claimed this PID, or -1.
	errorAt            int
	lastHeader         PESHeader
	lastHeaderLost     bool
	pcrDiscontinuities uint64

	// Output side.
	delivered []*Unit // given to the handler, not emitted yet
	out       ccOut
	delta     uint8 // added to the counter of kept packets
	rebase    bool  // recompute delta at the next kept packet
	lastOut   *slot // last packet emitted that is still queued
}

// fedMark remembers where the payload of an input packet was appended, so
// that it can be taken back if the packet turns out to be untrustworthy.
type fedMark struct {
	ps    *pidState
	unit  *Unit
	start int // len(ps.buf) before the payload was appended
}

// Transformer is an io.Reader that yields the transformed transport stream.
type Transformer struct {
	reader *PacketReader
	config Config

	kinds    [pidCount]uint8
	counters [pidCount]ccState
	states   map[uint16]*pidState
	retired  map[uint16]*pidState // PIDs that were selected earlier
	order    []*pidState          // selected PIDs in selection order
	psi      *psiTracker
	clocks   map[uint16]*pcrState

	q      queue
	out    []byte
	outPos int
	count  uint64 // packets read so far
	// fed holds the payloads appended by the two most recent packets, the
	// latest one last.
	fed [2]fedMark
	// plausible tells that the most recent packet continued a known PID
	// without a continuity error, which garbage read as a packet hardly does.
	plausible bool
	finished  bool
	err       error

	headers    []byte
	headerEnds []int
	keep       [maxPayload]byte
}

// NewTransformer creates a Transformer reading from input. Nothing is read
// until the first call to Read or WriteTo, so errors of the input, including
// ErrSyncNotFound and ErrUnsupportedPacketSize, surface there.
//
// The output is always a sequence of whole 188-byte packets. Packets of PIDs
// that are not selected pass through byte-identical and in order, and so do
// the units a Handler keeps. If the input is packet aligned from its first
// byte to its last and every Handler only calls Emitter.Keep, the output
// equals the input. Leading garbage, garbage between packets and a trailing
// partial packet are dropped.
//
// A Transformer runs no goroutines; an abandoned Transformer needs no cleanup.
func NewTransformer(input io.Reader, config Config) (t *Transformer) {
	if config.MaxPendingPackets <= 0 {
		config.MaxPendingPackets = DefaultMaxPendingPackets
	}
	if config.MaxUnitBytes <= 0 {
		config.MaxUnitBytes = DefaultMaxUnitBytes
	}
	if config.MaxIdlePackets <= 0 {
		config.MaxIdlePackets = DefaultMaxIdlePackets
	}
	t = &Transformer{
		reader:  NewPacketReader(input),
		config:  config,
		states:  map[uint16]*pidState{},
		retired: map[uint16]*pidState{},
		psi:     newPSITracker(),
		clocks:  map[uint16]*pcrState{},
		out:     make([]byte, 0, outTarget+PacketSize),
	}
	t.kinds[PIDPAT] = kindPSI
	return
}

// Read implements io.Reader.
func (t *Transformer) Read(p []byte) (n int, err error) {
	if len(p) == 0 {
		return
	}
	t.fill(min(len(p), outTarget))
	if t.outPos < len(t.out) {
		n = copy(p, t.out[t.outPos:])
		t.outPos += n
		return
	}
	err = t.err
	if err == nil {
		err = io.EOF
	}
	return
}

// WriteTo implements io.WriterTo, which lets io.Copy avoid an extra copy.
func (t *Transformer) WriteTo(w io.Writer) (n int64, err error) {
	for {
		t.fill(outTarget)
		if t.outPos == len(t.out) {
			err = t.err
			return
		}
		m, werr := w.Write(t.out[t.outPos:])
		t.outPos += m
		n += int64(m)
		if werr != nil {
			err = errors.Join(tsferrors.ErrFailedToWrite, werr)
			return
		}
	}
}

// fill produces output until at least target bytes are staged or the stream ends.
func (t *Transformer) fill(target int) {
	if t.outPos > 0 && len(t.out)-t.outPos < target {
		t.out = t.out[:copy(t.out, t.out[t.outPos:])]
		t.outPos = 0
	}
	for len(t.out)-t.outPos < target {
		if t.drain(target) {
			continue
		}
		if t.err != nil || t.finished {
			return
		}
		t.step()
	}
}

// drain moves final packets from the head of the queue to the output until
// target bytes are staged and reports whether it moved any.
func (t *Transformer) drain(target int) (moved bool) {
	for s := t.q.head; s != nil && s.final && len(t.out)-t.outPos < target; s = t.q.head {
		t.out = append(t.out, s.data[:]...)
		if s.ps != nil && s.ps.lastOut == s {
			s.ps.lastOut = nil
		}
		t.q.popFront()
		moved = true
	}
	return
}

// fail records the first error.
func (t *Transformer) fail(err error) {
	if t.err == nil && err != nil {
		t.err = err
	}
}

// handlerError records an error returned by a handler.
func (t *Transformer) handlerError(err error) {
	if err != nil {
		t.fail(errors.Join(tsferrors.ErrInternalError, err))
	}
}

// pass queues a packet that needs no processing.
func (t *Transformer) pass(packet []byte) {
	if t.q.head == nil {
		t.out = append(t.out, packet...)
		return
	}
	s := t.q.alloc()
	copy(s.data[:], packet)
	s.final = true
	t.q.pushBack(s)
}

// passOwned queues a packet of ps that belongs to no unit. It is written like
// a kept packet (see keepPacket) and remembered as the last output of the PID.
func (t *Transformer) passOwned(ps *pidState, packet []byte, kind slotKind) {
	if t.q.head == nil {
		n := len(t.out)
		t.out = append(t.out, packet...)
		t.keepPacket(ps, t.out[n:], kind)
		return
	}
	s := t.q.alloc()
	copy(s.data[:], packet)
	s.ps, s.kind = ps, kind
	t.q.pushBack(s)
	t.keepSlot(ps, s)
	ps.lastOut = s
}

// step reads and processes one input packet.
func (t *Transformer) step() {
	packet, skipped, err := t.reader.Next()
	if skipped > 0 {
		offset := t.reader.Offset()
		if err != nil {
			offset += PacketSize
		}
		t.syncLoss(offset)
	}
	if err == io.EOF {
		t.finish()
		return
	}
	if err != nil {
		t.fail(err)
		return
	}
	t.count++
	offset := t.reader.Offset()
	p := ParsePacket(packet)
	t.fed[0], t.fed[1], t.plausible = t.fed[1], fedMark{}, false
	switch {
	case p.TEI || !p.Valid:
		t.untrusted(packet, &p, offset)
	case p.PID == PIDNull:
		t.plausible = true
		t.pass(packet)
	default:
		if p.HasPCR {
			if clock := t.clocks[p.PID]; clock != nil {
				clock.value, clock.offset = p.PCR, offset
			}
		}
		if p.Discontinuity {
			if clock := t.clocks[p.PID]; clock != nil {
				clock.discontinuities++
			}
		}
		switch t.kinds[p.PID] {
		case kindSelected:
			t.feedSelected(t.states[p.PID], packet, &p, offset)
		case kindPSI:
			t.feedPSI(packet, &p, offset)
		case kindRetired:
			kind := slotNormal
			if t.check(&p, offset) == ccDuplicate {
				kind = slotDuplicate
			}
			ps := t.retired[p.PID]
			t.passOwned(ps, packet, kind)
			if !ps.shifting() {
				t.kinds[p.PID] = kindOther
			}
		default:
			t.check(&p, offset)
			t.pass(packet)
		}
	}
	if head := t.q.head; head != nil && !head.final && t.err == nil {
		idle := t.q.n > t.config.MaxIdlePackets && t.count-head.ps.lastUse > uint64(t.config.MaxIdlePackets)
		if t.q.n > t.config.MaxPendingPackets || idle {
			t.relieve(head.ps, idle)
		}
	}
}

// check runs the continuity check of a PID that is neither selected nor PSI
// and reports a loss. The previous packet is not kept for such PIDs, so a
// repeated counter is assumed to be a duplicate, unless discontinuity_indicator
// offers the better explanation.
func (t *Transformer) check(p *Packet, offset int64) (result ccResult) {
	state := &t.counters[p.PID]
	known := state.valid
	result, lost := state.classify(p, !p.Discontinuity, false)
	if result == ccLoss {
		t.loss(Loss{PID: p.PID, InputOffset: offset, Packets: lost, Cause: CauseContinuity})
	}
	t.plausible = known && result != ccLoss
	return
}

// loss reports a loss event and marks the open units of all selected PIDs
// except those in self as suspect.
func (t *Transformer) loss(loss Loss, self ...*pidState) {
	if t.config.OnLoss != nil {
		t.config.OnLoss(loss)
	}
	for _, ps := range t.order {
		if ps.open != nil && !slices.Contains(self, ps) {
			ps.addSuspect(loss.Cause, loss.InputOffset)
		}
	}
}

// syncLoss handles input bytes that were skipped in front of offset.
//
// The packet in front of the skipped bytes was most likely cut short and
// completed with unrelated bytes, so its payload is taken back. If that
// packet does not look like a continuation of its PID, it probably is garbage
// that happened to start with a sync byte, and the cut packet is the one
// before it; then the payload of that one is taken back too.
func (t *Transformer) syncLoss(offset int64) {
	marks := t.fed
	oldest := 1
	if !t.plausible {
		oldest = 0
	}
	t.fed, t.plausible = [2]fedMark{}, false
	var self []*pidState
	for i := 1; i >= oldest; i-- {
		m := marks[i]
		if m.ps == nil || m.ps.open != m.unit || m.start > len(m.ps.buf) {
			continue
		}
		m.ps.takeBack(m.start, offset)
		self = append(self, m.ps)
	}
	t.loss(Loss{PID: PIDNull, InputOffset: offset, Cause: CauseSync}, self...)
}

// untrusted handles a packet with a transport error or an invalid header.
func (t *Transformer) untrusted(packet []byte, p *Packet, offset int64) {
	t.loss(Loss{PID: PIDNull, InputOffset: offset, Packets: 1, Cause: CauseTransportError}, nil)
	ps := t.states[p.PID]
	if ps == nil || ps.open == nil || p.PID == PIDNull {
		t.pass(packet)
		return
	}
	// The packet claims a selected PID: it becomes a slot of the open unit so
	// that a replacement can reuse it, but its content is never interpreted.
	ps.errorAt = len(ps.buf)
	s := t.attach(ps, packet)
	s.kind = slotUntrusted
}

// feedPSI handles a packet of the PAT or a PMT.
func (t *Transformer) feedPSI(packet []byte, p *Packet, offset int64) {
	assembler := t.psi.assemblers[p.PID]
	result := t.check(p, offset)
	if result == ccLoss {
		assembler.reset()
	}
	changed := false
	if result != ccDuplicate && p.HasPayload && p.Scrambling == 0 {
		assembler.feed(packet[p.PayloadOffset:], p.PUSI, func(section []byte) {
			if t.psi.section(p.PID, section) {
				changed = true
			}
		})
	}
	if changed {
		t.reselect()
	}
	t.pass(packet)
}

// reselect adapts the selected PIDs to the current PAT and PMTs.
func (t *Transformer) reselect() {
	type choice struct {
		program Program
		stream  Stream
	}
	var pids []uint16
	wanted := map[uint16]choice{}
	psi := map[uint16]bool{PIDPAT: true}
	for _, entry := range t.psi.pat {
		psi[entry.PMTPID] = true
	}
	for _, entry := range t.psi.pat {
		program, ok := t.psi.programs[entry.Number]
		if !ok {
			continue
		}
		for _, stream := range program.Streams {
			if _, seen := wanted[stream.PID]; seen || psi[stream.PID] || stream.PID == PIDNull {
				continue
			}
			wanted[stream.PID] = choice{program: program, stream: stream}
			pids = append(pids, stream.PID)
		}
	}
	// Release the streams that disappeared or changed their type.
	for _, ps := range slices.Clone(t.order) {
		if c, ok := wanted[ps.pid]; ok && c.stream.Type == ps.stream.Type {
			continue
		}
		t.teardown(ps, CloseReselect, FlushReselect)
		delete(t.states, ps.pid)
		t.order = slices.DeleteFunc(t.order, func(o *pidState) bool { return o == ps })
		t.counters[ps.pid] = ps.cc
		// The state stays around: packets that are still queued refer to it,
		// and the counter shift of the handler must go on (see keepPacket).
		t.retired[ps.pid] = ps
		t.kinds[ps.pid] = kindOther
		if ps.shifting() {
			t.kinds[ps.pid] = kindRetired
		}
	}
	for pid := range t.kinds {
		if t.kinds[pid] == kindPSI && !psi[uint16(pid)] {
			t.kinds[pid] = kindOther
		}
	}
	for pid := range psi {
		t.kinds[pid] = kindPSI
	}
	// Follow the clocks of the announced programs.
	clocks := map[uint16]*pcrState{}
	for _, program := range t.psi.programs {
		if program.PCRPID == PIDNull {
			continue
		}
		clock := t.clocks[program.PCRPID]
		if clock == nil {
			clock = &pcrState{value: NoPCR, offset: -1}
		}
		clocks[program.PCRPID] = clock
	}
	t.clocks = clocks
	// Offer the streams that are not selected yet.
	for _, pid := range pids {
		c := wanted[pid]
		if ps := t.states[pid]; ps != nil {
			ps.stream, ps.pcrPID = c.stream, c.program.PCRPID
			continue
		}
		if t.config.Select == nil {
			continue
		}
		handler := t.config.Select(c.program, c.stream)
		if handler == nil {
			continue
		}
		ps := t.retired[pid]
		if ps == nil {
			ps = &pidState{pid: pid}
			ps.emitter = Emitter{t: t, ps: ps}
		}
		delete(t.retired, pid)
		// The output side of a PID that was selected before lives on, so that
		// its counters stay continuous; the input side starts afresh.
		shifting := t.kinds[pid] == kindRetired
		*ps = pidState{
			pid:     pid,
			pcrPID:  c.program.PCRPID,
			stream:  c.stream,
			handler: handler,
			emitter: ps.emitter,
			cc:      t.counters[pid],
			errorAt: -1,
			out:     ps.out,
			delta:   ps.delta,
			rebase:  ps.rebase,
			lastOut: ps.lastOut,
			lastUse: t.count,
		}
		if !shifting {
			ps.out, ps.delta, ps.rebase = ccOut{last: -1}, 0, false
			if ps.cc.valid {
				ps.out.last = int(ps.cc.last)
			}
		}
		t.states[pid] = ps
		t.order = append(t.order, ps)
		t.kinds[pid] = kindSelected
	}
}

// feedSelected handles a valid packet of a selected PID.
func (t *Transformer) feedSelected(ps *pidState, packet []byte, p *Packet, offset int64) {
	ps.lastUse = t.count
	known := ps.cc.valid
	result, lost := ps.cc.classify(p, !ps.hasPrev || samePacket(ps.previous[:], packet), ps.hasPrev)
	t.plausible = known && result != ccLoss
	duplicate := result == ccDuplicate
	if p.HasPayload && !duplicate {
		copy(ps.previous[:], packet)
		ps.hasPrev = true
	}
	if result == ccLoss {
		t.loss(Loss{PID: p.PID, InputOffset: offset, Packets: lost, Cause: CauseContinuity}, ps)
	}
	start := p.PUSI && p.HasPayload && !duplicate
	if ps.open == nil && !start {
		// Before the first PES start nothing can be assembled.
		kind := slotNormal
		if duplicate {
			kind = slotDuplicate
		}
		t.passOwned(ps, packet, kind)
		return
	}
	if result == ccLoss && ps.open != nil {
		ps.addGap(lost, CauseContinuity, offset)
	}
	if start {
		lostBefore := 0
		if ps.open == nil {
			if result == ccLoss {
				lostBefore = lost
			}
			if ps.out.last < 0 {
				ps.out.last = int((p.CC - 1) & 0x0F)
			}
		} else if u := ps.open; u.Continuation && u.packets == 0 && len(u.Gaps) == 0 && len(u.Suspects) == 0 {
			// The PES packet ended exactly where it was split, so there is
			// nothing to continue and nothing to deliver.
			ps.open = nil
		} else {
			if n := len(ps.open.Gaps); n > 0 && ps.open.Gaps[n-1].Offset == len(ps.buf) {
				lostBefore = ps.open.Gaps[n-1].Packets
			}
			t.deliver(ps, t.closeUnit(ps, CloseNextStart))
		}
		t.openUnit(ps, false)
		ps.open.LostBefore = lostBefore
		ps.open.RandomAccess = p.RandomAccess
	}
	s := t.attach(ps, packet)
	if ps.open.packets == 1 {
		ps.open.InputOffset = offset
	}
	if p.Discontinuity {
		ps.open.Discontinuity = true
	}
	switch {
	case duplicate:
		s.kind = slotDuplicate
	case !p.HasPayload:
	case p.Scrambling != 0:
		ps.addGap(1, CauseScrambled, offset)
	default:
		t.fed[1] = fedMark{ps: ps, unit: ps.open, start: len(ps.buf)}
		ps.buf = append(ps.buf, packet[p.PayloadOffset:]...)
	}
	if len(ps.buf) > t.config.MaxUnitBytes {
		t.split(ps)
	}
}

// attach queues packet as a pending slot of the open unit of ps.
func (t *Transformer) attach(ps *pidState, packet []byte) (s *slot) {
	s = t.q.alloc()
	copy(s.data[:], packet)
	s.ps = ps
	t.q.pushBack(s)
	u := ps.open
	if u.last != nil {
		u.last.unext = s
	} else {
		u.first = s
	}
	u.last = s
	u.packets++
	return
}

// addGap records a loss on this PID at the current end of the open unit.
func (ps *pidState) addGap(packets int, cause Cause, offset int64) {
	u := ps.open
	if ps.errorAt == len(ps.buf) {
		cause |= CauseTransportError
	}
	if n := len(u.Gaps); n > 0 && u.Gaps[n-1].Offset == len(ps.buf) {
		u.Gaps[n-1].Packets += packets
		u.Gaps[n-1].Cause |= cause
		return
	}
	u.Gaps = append(u.Gaps, Gap{Offset: len(ps.buf), Packets: packets, Cause: cause, InputOffset: offset})
}

// takeBack removes the bytes of the open unit from start on, which came from
// a packet that cannot be trusted, and records a gap in their place. offset
// is the input offset behind the skipped bytes.
func (ps *pidState) takeBack(start int, offset int64) {
	u := ps.open
	ps.buf = ps.buf[:start]
	packets, cause := 1, CauseSync
	n := len(u.Gaps)
	for ; n > 0 && u.Gaps[n-1].Offset > start; n-- {
		packets += u.Gaps[n-1].Packets
		cause |= u.Gaps[n-1].Cause
	}
	u.Gaps = u.Gaps[:n]
	n = len(u.Suspects)
	for n > 0 && u.Suspects[n-1].Offset > start {
		n--
	}
	u.Suspects = u.Suspects[:n]
	ps.errorAt = min(ps.errorAt, start)
	ps.addGap(packets, cause, offset)
}

// shifting reports whether packets of the PID that are passed on need their
// continuity_counter adjusted.
func (ps *pidState) shifting() (ok bool) {
	ok = ps.delta != 0 || ps.rebase || ps.out.skip
	return
}

// addSuspect records a loss elsewhere at the current end of the open unit.
func (ps *pidState) addSuspect(cause Cause, offset int64) {
	u := ps.open
	if n := len(u.Suspects); n > 0 && u.Suspects[n-1].Offset == len(ps.buf) {
		u.Suspects[n-1].Cause |= cause
		return
	}
	u.Suspects = append(u.Suspects, Suspect{Offset: len(ps.buf), Cause: cause, InputOffset: offset})
}

// openUnit starts a new unit on ps.
func (t *Transformer) openUnit(ps *pidState, continuation bool) {
	u := &Unit{
		Stream:         ps.stream,
		Continuation:   continuation,
		DeclaredLength: -1,
		PCR:            NoPCR,
		PCRInputOffset: -1,
		ps:             ps,
	}
	if clock := t.clocks[ps.pcrPID]; clock != nil {
		u.PCR, u.PCRInputOffset = clock.value, clock.offset
		if !continuation {
			u.PCRDiscontinuity = clock.discontinuities != ps.pcrDiscontinuities
			ps.pcrDiscontinuities = clock.discontinuities
		}
	}
	ps.open = u
	ps.errorAt = -1
}

// closeUnit finishes the open unit of ps and returns it.
func (t *Transformer) closeUnit(ps *pidState, reason CloseReason) (u *Unit) {
	u = ps.open
	buf := ps.buf
	ps.open = nil
	ps.buf = make([]byte, 0, len(buf)+len(buf)/4+PacketSize)
	u.Closed = reason
	u.Payload = buf
	if u.Continuation {
		u.Header, u.HeaderLost = ps.lastHeader, ps.lastHeaderLost
		return
	}
	header, headerLen, payloadLen, err := ParsePESHeader(buf)
	if err == nil && len(u.Gaps) > 0 && u.Gaps[0].Offset < headerLen {
		err = tsferrors.ErrInvalidPES
	}
	if err != nil {
		u.Header = PESHeader{PTS: NoTimestamp, DTS: NoTimestamp}
		u.HeaderLost = true
	} else {
		u.Header = header
		u.RawHeader = buf[:headerLen:headerLen]
		u.Payload = buf[headerLen:]
		u.DeclaredLength = payloadLen
		for i := range u.Gaps {
			u.Gaps[i].Offset -= headerLen
		}
		for i := range u.Suspects {
			u.Suspects[i].Offset = max(u.Suspects[i].Offset-headerLen, 0)
		}
	}
	ps.lastHeader, ps.lastHeaderLost = u.Header, u.HeaderLost
	return
}

// deliver hands a closed unit to the handler of ps.
func (t *Transformer) deliver(ps *pidState, u *Unit) {
	ps.delivered = append(ps.delivered, u)
	if t.err != nil {
		return
	}
	t.handlerError(ps.handler.Unit(u, &ps.emitter))
}

// flush makes the handler of ps emit everything and keeps the rest.
func (t *Transformer) flush(ps *pidState, reason FlushReason) {
	if t.err == nil {
		t.handlerError(ps.handler.Flush(&ps.emitter, reason))
	}
	for len(ps.delivered) > 0 {
		t.keepUnit(ps, ps.delivered[0])
	}
}

// split cuts the open unit of ps and continues it in a new unit.
func (t *Transformer) split(ps *pidState) {
	t.deliver(ps, t.closeUnit(ps, CloseSplit))
	t.openUnit(ps, true)
}

// relieve releases the packets that ps holds back. idle tells that the
// stream stalled, in which case its open unit is cut regardless of its size.
func (t *Transformer) relieve(ps *pidState, idle bool) {
	t.flush(ps, FlushPressure)
	pending := t.q.n
	s := t.q.head
	for s != nil && s.final {
		s = s.next
		pending--
	}
	if s == nil || s.ps != ps || ps.open == nil || ps.open.packets == 0 {
		return
	}
	if idle || pending > t.config.MaxPendingPackets {
		t.split(ps)
		t.flush(ps, FlushPressure)
	}
}

// teardown closes the open unit of ps and flushes its handler.
func (t *Transformer) teardown(ps *pidState, closed CloseReason, reason FlushReason) {
	if ps.open != nil {
		if ps.open.packets > 0 {
			t.deliver(ps, t.closeUnit(ps, closed))
		}
		ps.open = nil
	}
	t.flush(ps, reason)
}

// finish ends the stream: every open unit is delivered and every handler flushed.
func (t *Transformer) finish() {
	for _, ps := range t.order {
		t.teardown(ps, CloseEndOfStream, FlushEndOfStream)
	}
	t.finished = true
}
