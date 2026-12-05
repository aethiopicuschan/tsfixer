package ts

import (
	"errors"

	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

// Emitter writes the outcome for the units of one PID into the output stream.
// It is only valid during the Handler call it was passed to.
type Emitter struct {
	t  *Transformer
	ps *pidState
}

// check validates that u is the next unit to emit. skip is true if u was
// already written (for example automatically after a Flush).
func (e *Emitter) check(u *Unit) (skip bool, err error) {
	switch {
	case u == nil || u.ps != e.ps:
		err = errors.Join(tsferrors.ErrInvalidEmit, errors.New("unit does not belong to this stream"))
	case u.emitted:
		skip = true
	case len(e.ps.delivered) == 0 || e.ps.delivered[0] != u:
		err = errors.Join(tsferrors.ErrInvalidEmit, errors.New("unit emitted out of order"))
	}
	return
}

// Keep passes the original packets of u through unchanged. u must be the
// oldest unit that was not emitted yet. Keeping a unit that was already
// emitted (see Unit.Emitted) does nothing.
//
// The bytes are untouched except for the continuity_counter, which is
// shifted to stay continuous with packets that were rewritten or inserted
// earlier on this PID. Counter jumps of the input inside or between kept
// units stay visible.
func (e *Emitter) Keep(u *Unit) (err error) {
	skip, err := e.check(u)
	if skip || err != nil {
		return
	}
	e.t.keepUnit(e.ps, u)
	return
}

// Replace substitutes the packets of u by pes, re-packetized into the packet
// slots of u. u must be the oldest unit that was not emitted yet; replacing a
// unit that was already emitted does nothing. The number and the sizes of
// pes are free: one unit may become several PES packets or none at all
// (Replace with no pes removes the unit).
//
// Every PES packet starts in a new transport packet. Packets are inserted
// after the last slot of u if pes needs more room; a unit without packets
// (see Unit.Packets) is written where InsertBefore would put it. Unused slots become null
// packets, or adaptation-only packets if they carry a PCR or other
// adaptation field data, so no PCR is ever lost or moved. Rewritten packets
// are never scrambled and get consecutive continuity counters; the next kept
// packet of the PID is renumbered to follow them. This also hides a loss
// that sat between u and the next unit: call MarkLoss after Replace if that
// loss must stay visible to downstream demultiplexers.
//
// The pieces of a PES packet that was cut (Closed == CloseSplit followed by
// Continuation units) can be replaced one by one: give the first piece its
// header and write the others with PES.Continuation set. When u was closed
// with CloseSplit and declared a length, the PES_packet_length written for
// the last PES packet started in pes also counts the bytes the input still
// had to deliver in the following pieces (DeclaredLength - len(Payload)), so
// that keeping those pieces leaves a consistent PES packet.
//
// It fails with ErrPESTooLarge, before anything is written, if a bounded
// non-video PES packet exceeds 65535 bytes.
func (e *Emitter) Replace(u *Unit, pes ...PES) (err error) {
	skip, err := e.check(u)
	if skip || err != nil {
		return
	}
	t, ps := e.t, e.ps
	remainder := 0
	if u.Closed == CloseSplit && u.DeclaredLength > len(u.Payload) {
		remainder = u.DeclaredLength - len(u.Payload)
	}
	if t.headers, t.headerEnds, err = appendHeaders(t.headers, t.headerEnds, pes, remainder); err != nil {
		return
	}
	// ps.lastOut follows the packets as they are written, so that packets
	// which do not fit into the slots of u land right behind them, or, for a
	// unit without slots, behind the last packet emitted before.
	cur := u.first
	packetize(ps.pid, pes, t.headers, t.headerEnds, &ps.out, func() (tg target) {
		if cur != nil {
			tg = t.reuse(cur)
			ps.lastOut = cur
			cur = cur.unext
			return
		}
		tg.dst = t.place(ps)
		return
	})
	for ; cur != nil; cur = cur.unext {
		tg := t.reuse(cur)
		if tg.keep != nil {
			writeAdaptationOnly(tg, ps.pid, ps.out.adaptation())
		} else {
			writeNull(tg.dst)
		}
		ps.lastOut = cur
	}
	ps.rebase = true
	t.emitted(ps, u)
	return
}

// place links a new, final packet as the next output packet of ps and
// returns its bytes: behind the last packet emitted for the PID, or at the
// head of the queue once that one was written, which is in front of every
// packet of the PID that is not emitted yet.
func (t *Transformer) place(ps *pidState) (dst []byte) {
	s := t.q.alloc()
	t.q.insertAfter(ps.lastOut, s)
	ps.lastOut = s
	s.ps, s.final = ps, true
	dst = s.data[:]
	return
}

// InsertBefore adds pes as new packets immediately before the first packet
// of u, which must be the oldest unit not yet emitted. It is meant for PES
// packets that were lost entirely between the previously emitted unit and u.
// If u was already emitted or has no packets (see Unit.Packets), the packets
// are added like Append does, which is the same place.
//
// Inserted packets carry no PCR and sit where the surviving data resumes, so
// they arrive later than the lost originals did. Time stamps stay correct,
// which is what file based decoders use; a strict T-STD buffer model is not
// maintained.
func (e *Emitter) InsertBefore(u *Unit, pes ...PES) (err error) {
	skip, err := e.check(u)
	if err != nil {
		return
	}
	if skip || u.first == nil {
		err = e.Append(pes...)
		return
	}
	t, ps := e.t, e.ps
	err = e.insert(pes, func() (dst []byte) {
		s := t.q.alloc()
		t.q.insertBefore(u.first, s)
		ps.lastOut = s
		s.ps, s.final = ps, true
		dst = s.data[:]
		return
	})
	return
}

// Append adds pes as new packets after the last packet emitted for this PID
// and before any packet of it that is not emitted yet, as early in the
// output as still possible. It is meant for the end of the stream and for
// Handler.Flush.
func (e *Emitter) Append(pes ...PES) (err error) {
	t, ps := e.t, e.ps
	err = e.insert(pes, func() (dst []byte) {
		dst = t.place(ps)
		return
	})
	return
}

// insert packetizes pes into the new packets that next supplies.
func (e *Emitter) insert(pes []PES, next func() (dst []byte)) (err error) {
	if len(pes) == 0 {
		return
	}
	t, ps := e.t, e.ps
	if t.headers, t.headerEnds, err = appendHeaders(t.headers, t.headerEnds, pes, 0); err != nil {
		return
	}
	packetize(ps.pid, pes, t.headers, t.headerEnds, &ps.out, func() (tg target) {
		tg.dst = next()
		return
	})
	ps.rebase = true
	return
}

// MarkLoss makes the next packet with a payload written for this PID skip
// one continuity_counter value, so that downstream demultiplexers still see
// that data was lost at this point.
func (e *Emitter) MarkLoss() {
	e.ps.out.skip = true
}

// reuse prepares the slot of an input packet for being rewritten.
func (t *Transformer) reuse(s *slot) (tg target) {
	tg = t.rewrite(s.data[:], s.kind)
	s.final = true
	s.kind = slotNormal
	return
}

// rewrite prepares the bytes of an input packet for being rewritten: the
// adaptation field data worth keeping is saved, unless the packet is untrusted.
func (t *Transformer) rewrite(data []byte, kind slotKind) (tg target) {
	tg.dst = data
	if kind != slotUntrusted {
		tg.priority = data[1]&0x20 != 0
		if keep := keptAdaptation(data); keep != nil {
			tg.keep = t.keep[:copy(t.keep[:], keep)]
		}
	}
	return
}

// keepUnit writes the slots of u unchanged and marks it emitted.
func (t *Transformer) keepUnit(ps *pidState, u *Unit) {
	for s := u.first; s != nil; s = s.unext {
		t.keepSlot(ps, s)
	}
	if u.last != nil {
		ps.lastOut = u.last
	}
	t.emitted(ps, u)
}

// keepSlot finalizes one input packet, adjusting only its continuity counter.
func (t *Transformer) keepSlot(ps *pidState, s *slot) {
	s.final = true
	t.keepPacket(ps, s.data[:], s.kind)
}

// keepPacket adjusts the continuity counter of an input packet of ps that is
// passed on, so that it follows the packets written before it on the PID.
func (t *Transformer) keepPacket(ps *pidState, data []byte, kind slotKind) {
	if kind == slotUntrusted {
		return
	}
	hasPayload := data[3]&0x10 != 0
	counter := data[3] & 0x0F
	if ps.rebase {
		if kind == slotDuplicate {
			// The packet it repeated was rewritten, so it repeats nothing
			// now; only its adaptation field data is worth keeping.
			if tg := t.rewrite(data, kind); tg.keep != nil {
				writeAdaptationOnly(tg, ps.pid, ps.out.adaptation())
			} else {
				writeNull(tg.dst)
			}
			return
		}
		expected := ps.out.last
		if hasPayload {
			expected++
		}
		ps.delta = uint8(expected-int(counter)) & 0x0F
		ps.rebase = false
	}
	if kind == slotDuplicate || !hasPayload {
		if ps.delta != 0 {
			data[3] = data[3]&0xF0 | (counter+ps.delta)&0x0F
		}
		return
	}
	if ps.out.skip {
		ps.delta = (ps.delta + 1) & 0x0F
		ps.out.skip = false
	}
	counter = (counter + ps.delta) & 0x0F
	data[3] = data[3]&0xF0 | counter
	ps.out.last = int(counter)
}

// emitted removes u from the units awaiting emission.
func (t *Transformer) emitted(ps *pidState, u *Unit) {
	u.emitted = true
	u.first, u.last = nil, nil
	ps.delivered = ps.delivered[:copy(ps.delivered, ps.delivered[1:])]
}
