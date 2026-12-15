package ts

import "slices"

// Cause is a bit set describing why data is missing.
type Cause uint8

const (
	// CauseContinuity means a continuity_counter jump was observed.
	CauseContinuity Cause = 1 << iota
	// CauseScrambled means a packet was still scrambled and its payload was discarded.
	CauseScrambled
	// CauseTransportError means a packet had transport_error_indicator set or an invalid header.
	CauseTransportError
	// CauseSync means input bytes were skipped to regain packet synchronization.
	CauseSync
)

// CloseReason tells why a Unit ended.
type CloseReason uint8

const (
	// CloseNextStart means the next PES packet of the PID started (the normal case).
	CloseNextStart CloseReason = iota
	// CloseEndOfStream means the input ended. A short payload is no evidence of damage.
	CloseEndOfStream
	// CloseReselect means the PID left the PMT or changed its stream_type.
	CloseReselect
	// CloseSplit means the unit was cut because of Config.MaxUnitBytes,
	// Config.MaxPendingPackets or Config.MaxIdlePackets. The PES packet goes
	// on in the next unit, which has Continuation set, unless it ended
	// exactly at the cut.
	CloseSplit
)

// Gap marks a position in Unit.Payload where data of this PID was lost.
type Gap struct {
	// Offset is the index into Unit.Payload of the first byte received after
	// the loss; bytes before Offset were received before it. It may equal
	// len(Payload) when the loss is at the very end of the unit.
	Offset int
	// Packets is the minimum number of lost packets (at least 1). For
	// CauseContinuity the true number is Packets + 16*k for an unknown k >= 0.
	Packets int
	// Cause tells how the loss was detected. Several causes may be combined.
	Cause Cause
	// InputOffset is the input byte offset of the first packet received after the loss.
	InputOffset int64
}

// Suspect marks a position in Unit.Payload at which a loss was observed on
// another PID, a packet with a transport error was seen, or packet
// synchronization was lost, without a continuity error on this PID. Losses of
// a multiple of 16 packets are invisible to the continuity counter, so the
// elementary stream should be checked with extra care around a Suspect.
type Suspect struct {
	// Offset is the index into Unit.Payload of the first byte received after the event.
	Offset int
	// Cause tells what was observed.
	Cause Cause
	// InputOffset is the input byte offset at which the event was observed.
	InputOffset int64
}

// Loss is a damage event on any PID, reported through Config.OnLoss.
type Loss struct {
	// PID is the affected PID (PIDNull if it cannot be attributed).
	PID uint16
	// InputOffset is the input byte offset where the loss was detected.
	InputOffset int64
	// Packets is the minimum number of lost packets (0 if unknown).
	Packets int
	// Cause tells how the loss was detected.
	Cause Cause
}

// Unit is one reassembled PES packet of a selected PID together with its
// damage information. The exported fields are not modified after delivery
// and stay valid after the unit was emitted.
type Unit struct {
	// Stream is the PMT entry of the PID this unit was received on.
	Stream Stream
	// Header is the parsed PES header. If HeaderLost is set only the time
	// stamps are meaningful and they are NoTimestamp.
	Header PESHeader
	// RawHeader holds the original PES header bytes (nil if HeaderLost or
	// Continuation). Pass it as PES.RawHeader to reproduce the header exactly.
	RawHeader []byte
	// Payload is the elementary stream data with the PES header removed.
	// Bytes carried by lost packets are simply absent; see Gaps.
	Payload []byte
	// Gaps lists the positions in Payload where packets were lost, in
	// ascending Offset order. Never scan for start codes or sync words across
	// a gap offset; use Segments or Boundaries.
	Gaps []Gap
	// Suspects lists the positions in Payload at which a loss elsewhere in
	// the stream was observed, in ascending Offset order.
	Suspects []Suspect
	// DeclaredLength is the payload length announced by PES_packet_length, or
	// -1 for an unbounded PES packet, a lost header or a continuation.
	DeclaredLength int
	// HeaderLost reports that the PES header is missing or unparsable. Payload
	// then holds every received byte and the bytes up to the first gap are
	// untrustworthy.
	HeaderLost bool
	// Continuation reports that the unit continues the PES packet of the
	// previous unit, which was closed with CloseSplit. Header is a copy of the
	// header of that unit. A continuation is not damage. To rewrite one
	// without starting a new PES packet, set PES.Continuation.
	Continuation bool
	// Closed tells why the unit ended.
	Closed CloseReason
	// LostBefore is the minimum number of packets lost between the last byte
	// of the previous unit and the first byte of this one (0 if none), so
	// whole PES packets may be missing in between. The previous unit then
	// carries a Gap at Offset == len(Payload) with the same count.
	LostBefore int
	// Discontinuity reports that a packet of this PID carried
	// discontinuity_indicator while this unit was assembled.
	Discontinuity bool
	// RandomAccess is the random_access_indicator of the first packet.
	RandomAccess bool
	// PCR is the most recent PCR of the program observed up to the first
	// packet of the unit, or NoPCR.
	PCR PCR
	// PCRInputOffset is the input byte offset of the packet that carried PCR, or -1.
	PCRInputOffset int64
	// PCRDiscontinuity reports a discontinuity_indicator on the PCR PID
	// between the first packet of the previous unit of this PID and the first
	// packet of this unit, so time stamps of the two are not comparable.
	PCRDiscontinuity bool
	// InputOffset is the input byte offset of the first packet of the unit.
	InputOffset int64

	ps      *pidState
	first   *slot
	last    *slot
	packets int
	emitted bool
}

// GapBefore reports whether packets were lost between the previous unit and this one.
func (u *Unit) GapBefore() (ok bool) {
	ok = u.LostBefore > 0
	return
}

// Truncated reports whether a bounded unit that was closed by the next PES
// start holds fewer bytes than declared.
func (u *Unit) Truncated() (ok bool) {
	ok = u.Closed == CloseNextStart && u.DeclaredLength >= 0 && len(u.Payload) < u.DeclaredLength
	return
}

// Overrun reports whether a bounded unit holds more bytes than declared, which
// means a later PES start was lost and its data was appended.
func (u *Unit) Overrun() (ok bool) {
	ok = u.DeclaredLength >= 0 && len(u.Payload) > u.DeclaredLength
	return
}

// Damaged reports whether the unit's own data is affected:
// len(Gaps) > 0 || HeaderLost || Truncated() || Overrun().
// LostBefore, Suspects, Continuation and CloseSplit alone do not make a unit damaged.
func (u *Unit) Damaged() (ok bool) {
	ok = len(u.Gaps) > 0 || u.HeaderLost || u.Truncated() || u.Overrun()
	return
}

// Segments returns the non-empty contiguous runs of Payload between gaps, in order.
func (u *Unit) Segments() (segments [][]byte) {
	start := 0
	for _, gap := range u.Gaps {
		if gap.Offset > start {
			segments = append(segments, u.Payload[start:gap.Offset])
			start = gap.Offset
		}
	}
	if start < len(u.Payload) {
		segments = append(segments, u.Payload[start:])
	}
	return
}

// Boundaries returns the sorted, de-duplicated offsets of all Gaps and
// Suspects. An elementary stream scanner must reset its state at each of them.
func (u *Unit) Boundaries() (offsets []int) {
	for _, gap := range u.Gaps {
		offsets = append(offsets, gap.Offset)
	}
	for _, suspect := range u.Suspects {
		offsets = append(offsets, suspect.Offset)
	}
	slices.Sort(offsets)
	offsets = slices.Compact(offsets)
	return
}

// Packets returns the number of transport packets the unit occupies in the
// input, which is the number of packet slots Emitter.Replace can reuse
// without inserting packets.
func (u *Unit) Packets() (n int) {
	n = u.packets
	return
}

// Emitted reports whether the unit was already written to the output, either
// by the handler or automatically after Handler.Flush.
func (u *Unit) Emitted() (ok bool) {
	ok = u.emitted
	return
}
