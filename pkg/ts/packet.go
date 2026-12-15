package ts

// PacketSize is the size of an MPEG-2 transport stream packet in bytes.
const PacketSize = 188

// SyncByte is the first byte of every transport stream packet.
const SyncByte = 0x47

const (
	// PIDPAT is the PID that carries the program association table.
	PIDPAT uint16 = 0x0000
	// PIDNull is the PID of null packets.
	PIDNull uint16 = 0x1FFF
)

const (
	// StreamTypeMPEG2Video is the stream_type of ISO/IEC 13818-2 video.
	StreamTypeMPEG2Video uint8 = 0x02
	// StreamTypePrivatePES is the stream_type of PES private data (ARIB captions).
	StreamTypePrivatePES uint8 = 0x06
	// StreamTypeAACADTS is the stream_type of ISO/IEC 13818-7 audio with ADTS.
	StreamTypeAACADTS uint8 = 0x0F
	// StreamTypeH264 is the stream_type of H.264 video (one-seg).
	StreamTypeH264 uint8 = 0x1B
)

const (
	// pidCount is the number of possible PID values.
	pidCount = 0x2000
	// maxPayload is the number of bytes after the 4-byte packet header.
	maxPayload = PacketSize - 4
)

// Flags of the first byte of an adaptation field.
const (
	afDiscontinuity = 0x80
	afRandomAccess  = 0x40
	afESPriority    = 0x20
	afPCR           = 0x10
	afOPCR          = 0x08
	afSplicing      = 0x04
	afPrivate       = 0x02
	afExtension     = 0x01
	// afMeaningful selects the flags that make an adaptation field worth keeping when a packet is rewritten.
	afMeaningful = afDiscontinuity | afPCR | afOPCR | afSplicing | afPrivate | afExtension
)

// Packet is a parsed view of the header of one transport stream packet.
// It does not own any bytes.
type Packet struct {
	// TEI is the transport_error_indicator.
	TEI bool
	// PUSI is the payload_unit_start_indicator.
	PUSI bool
	// Priority is the transport_priority bit.
	Priority bool
	// PID is the packet identifier.
	PID uint16
	// Scrambling is the transport_scrambling_control value (0 means clear).
	Scrambling uint8
	// HasAdaptation reports whether an adaptation field is present.
	HasAdaptation bool
	// HasPayload reports whether a payload is present.
	HasPayload bool
	// CC is the continuity_counter.
	CC uint8
	// Discontinuity is the discontinuity_indicator of the adaptation field.
	Discontinuity bool
	// RandomAccess is the random_access_indicator of the adaptation field.
	RandomAccess bool
	// HasPCR reports whether the adaptation field carries a PCR.
	HasPCR bool
	// PCR is the program clock reference; valid only if HasPCR is true.
	PCR PCR
	// PayloadOffset is the offset of the first payload byte (PacketSize if none).
	PayloadOffset int
	// Valid is false if the header is structurally impossible: wrong sync byte,
	// adaptation_field_control 00, an adaptation_field_length out of range
	// (it must be 183 without payload and at most 182 with payload), or
	// optional fields overflowing the adaptation field. Null packets are
	// always valid as long as the sync byte is right.
	Valid bool
}

// ParsePacket parses the header and adaptation field of b, which must be
// PacketSize bytes long.
func ParsePacket(b []byte) (p Packet) {
	p.PayloadOffset = PacketSize
	if len(b) < PacketSize || b[0] != SyncByte {
		return
	}
	p.TEI = b[1]&0x80 != 0
	p.PUSI = b[1]&0x40 != 0
	p.Priority = b[1]&0x20 != 0
	p.PID = uint16(b[1]&0x1F)<<8 | uint16(b[2])
	p.Scrambling = b[3] >> 6
	p.HasAdaptation = b[3]&0x20 != 0
	p.HasPayload = b[3]&0x10 != 0
	p.CC = b[3] & 0x0F
	if p.PID == PIDNull {
		// The content of a null packet is undefined, so nothing else is interpreted.
		p.HasAdaptation = false
		p.HasPayload = true
		p.PayloadOffset = 4
		p.Valid = true
		return
	}
	if !p.HasAdaptation && !p.HasPayload {
		return
	}
	offset := 4
	if p.HasAdaptation {
		n := int(b[4])
		if p.HasPayload {
			if n > maxPayload-2 {
				return
			}
		} else if n != maxPayload-1 {
			return
		}
		offset = 5 + n
		if n > 0 {
			field := b[5:offset]
			if adaptationContentLen(field) < 0 {
				return
			}
			flags := field[0]
			p.Discontinuity = flags&afDiscontinuity != 0
			p.RandomAccess = flags&afRandomAccess != 0
			if flags&afPCR != 0 {
				base := int64(field[1])<<25 | int64(field[2])<<17 | int64(field[3])<<9 | int64(field[4])<<1 | int64(field[5])>>7
				extension := int64(field[5]&0x01)<<8 | int64(field[6])
				p.HasPCR = true
				p.PCR = PCR(base*300 + extension)
			}
		}
	}
	if p.HasPayload {
		p.PayloadOffset = offset
	}
	p.Valid = true
	return
}

// NullPacket returns a new null packet (PID 0x1FFF, payload filled with 0xFF).
func NullPacket() (b []byte) {
	b = make([]byte, PacketSize)
	writeNull(b)
	return
}

// writeNull overwrites b with a null packet.
func writeNull(b []byte) {
	b[0] = SyncByte
	b[1] = 0x1F
	b[2] = 0xFF
	b[3] = 0x10
	for i := 4; i < PacketSize; i++ {
		b[i] = 0xFF
	}
}

// adaptationContentLen returns the number of bytes that the flags and the
// optional fields occupy in an adaptation field (field starts at the flags
// byte and spans adaptation_field_length bytes). The rest is stuffing.
// It returns -1 if the optional fields do not fit.
func adaptationContentLen(field []byte) (n int) {
	flags := field[0]
	n = 1
	if flags&afPCR != 0 {
		n += 6
	}
	if flags&afOPCR != 0 {
		n += 6
	}
	if flags&afSplicing != 0 {
		n++
	}
	if flags&afPrivate != 0 {
		if n >= len(field) {
			return -1
		}
		n += 1 + int(field[n])
	}
	if flags&afExtension != 0 {
		if n >= len(field) {
			return -1
		}
		n += 1 + int(field[n])
	}
	if n > len(field) {
		return -1
	}
	return
}

// keptAdaptation returns the part of the adaptation field of the valid packet
// b that has to survive when the packet is rewritten: the flags byte and the
// optional fields, without stuffing. It returns nil if the adaptation field
// carries nothing but random_access_indicator, ES priority and stuffing.
func keptAdaptation(b []byte) (keep []byte) {
	if b[3]&0x20 == 0 || b[4] == 0 {
		return
	}
	field := b[5 : 5+int(b[4])]
	if field[0]&afMeaningful == 0 {
		return
	}
	n := adaptationContentLen(field)
	if n < 0 {
		return
	}
	keep = field[:n]
	return
}
