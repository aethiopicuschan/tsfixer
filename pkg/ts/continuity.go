package ts

// ccResult is the outcome of a continuity_counter check.
type ccResult uint8

const (
	// ccOK means the packet continues the stream.
	ccOK ccResult = iota
	// ccDuplicate means the packet is the one legal repetition of the previous packet.
	ccDuplicate
	// ccLoss means packets were lost before this packet.
	ccLoss
)

// ccState is the continuity_counter state of one PID.
type ccState struct {
	last    uint8
	valid   bool
	dupSeen bool
}

// classify applies the continuity_counter rules of ISO/IEC 13818-1 to a
// packet with a valid header and no transport error. identical tells whether
// the packet equals the previous packet of the PID that carried a payload;
// verified tells that this was really compared (callers that do not keep the
// previous packet pass an assumption). lost is the minimum number of lost
// packets; the true number is lost + 16*k.
//
// A repetition is recognised before discontinuity_indicator is honoured,
// because a duplicate repeats that flag too. Only one repetition is legal,
// but when the bytes were compared every further copy is a duplicate as well:
// reading it as a loss of 15 packets followed by the very same bytes would
// feed the repeated data to the elementary stream.
func (s *ccState) classify(p *Packet, identical bool, verified bool) (result ccResult, lost int) {
	switch {
	case p.PID == PIDNull:
		// The counter of null packets is undefined.
	case !s.valid:
		s.last, s.valid, s.dupSeen = p.CC, true, false
	case p.HasPayload && p.CC == s.last && identical && (verified || !s.dupSeen):
		result = ccDuplicate
		s.dupSeen = true
	case p.Discontinuity:
		// A signalled discontinuity excuses the counter of this packet.
		s.last, s.dupSeen = p.CC, false
	case !p.HasPayload:
		// The counter does not advance without a payload.
		if p.CC != s.last {
			result, lost = ccLoss, int((p.CC-s.last)&0x0F)
			s.last, s.dupSeen = p.CC, false
		}
	case p.CC == (s.last+1)&0x0F:
		s.last, s.dupSeen = p.CC, false
	case p.CC == s.last:
		// Exactly 16n-1 packets vanished in between; assume n is 1.
		result, lost = ccLoss, 15
		s.dupSeen = false
	default:
		result, lost = ccLoss, int((p.CC-s.last-1)&0x0F)
		s.last, s.dupSeen = p.CC, false
	}
	return
}

// samePacket reports whether packet b is a legal duplicate of packet a: the
// header and the payload are equal (a PCR in the adaptation field may differ).
func samePacket(a []byte, b []byte) (ok bool) {
	if [4]byte(a[:4]) != [4]byte(b[:4]) {
		return
	}
	offset := 4
	if a[3]&0x20 != 0 {
		if a[4] != b[4] {
			return
		}
		offset = 5 + int(a[4])
	}
	ok = offset <= PacketSize && string(a[offset:PacketSize]) == string(b[offset:PacketSize])
	return
}
