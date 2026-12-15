package ts

import (
	"errors"
	"fmt"

	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

// PESHeader is the parsed header of a PES packet.
type PESHeader struct {
	// StreamID is the stream_id (0xE0-0xEF video, 0xC0-0xDF audio, 0xBD/0xBF private).
	StreamID uint8
	// PTS is the presentation time stamp, or NoTimestamp.
	PTS Timestamp
	// DTS is the decoding time stamp, or NoTimestamp when absent (then DTS equals PTS).
	DTS Timestamp
	// Unbounded reports PES_packet_length == 0 (usual for video).
	Unbounded bool
	// DataAlignment is the data_alignment_indicator.
	DataAlignment bool
	// Priority is the PES_priority bit.
	Priority bool
	// Copyright is the copyright bit.
	Copyright bool
	// Original is the original_or_copy bit.
	Original bool
}

// DecodeTime returns the decoding time of the PES packet: DTS if present,
// otherwise PTS (which may be NoTimestamp).
func (h PESHeader) DecodeTime() (t Timestamp) {
	t = h.PTS
	if h.DTS.Valid() {
		t = h.DTS
	}
	return
}

// HasOptionalHeader reports whether PES packets with the given stream_id carry
// the optional header (flags, PTS/DTS). It is false for program_stream_map,
// padding_stream, private_stream_2 (ARIB superimpose), ECM, EMM,
// program_stream_directory, DSMCC_stream and H.222.1 type E.
func HasOptionalHeader(streamID uint8) (ok bool) {
	switch streamID {
	case 0xBC, 0xBE, 0xBF, 0xF0, 0xF1, 0xF2, 0xF8, 0xFF:
	default:
		ok = true
	}
	return
}

// isVideoStreamID reports whether streamID denotes a video stream, the only
// kind that may use PES_packet_length == 0 in a transport stream.
func isVideoStreamID(streamID uint8) (ok bool) {
	ok = streamID&0xF0 == 0xE0
	return
}

// invalidPES builds an ErrInvalidPES error.
func invalidPES(reason string) (err error) {
	err = errors.Join(tsferrors.ErrInvalidPES, errors.New(reason))
	return
}

// ParsePESHeader parses a PES header at the start of b. headerLen is the
// number of header bytes; payloadLen is the declared number of payload bytes,
// or -1 if the PES packet is unbounded. It fails with ErrInvalidPES if b is
// too short to hold the whole header, the start code prefix is wrong, or the
// marker bits / time stamp prefixes are invalid.
func ParsePESHeader(b []byte) (h PESHeader, headerLen int, payloadLen int, err error) {
	h.PTS, h.DTS = NoTimestamp, NoTimestamp
	if len(b) < 6 {
		err = invalidPES("header too short")
		return
	}
	if b[0] != 0 || b[1] != 0 || b[2] != 1 {
		err = invalidPES("missing start code prefix")
		return
	}
	h.StreamID = b[3]
	length := int(b[4])<<8 | int(b[5])
	if !HasOptionalHeader(h.StreamID) {
		headerLen = 6
		payloadLen = length
		return
	}
	if len(b) < 9 {
		err = invalidPES("header too short")
		return
	}
	if b[6]&0xC0 != 0x80 {
		err = invalidPES("invalid marker bits")
		return
	}
	h.Priority = b[6]&0x08 != 0
	h.DataAlignment = b[6]&0x04 != 0
	h.Copyright = b[6]&0x02 != 0
	h.Original = b[6]&0x01 != 0
	dataLen := int(b[8])
	headerLen = 9 + dataLen
	if len(b) < headerLen {
		err = invalidPES("header too short")
		return
	}
	switch b[7] >> 6 {
	case 2:
		if dataLen < 5 {
			err = invalidPES("PES_header_data_length too small")
			return
		}
		if h.PTS, err = parseTimestamp(b[9:14], 0x2); err != nil {
			return
		}
	case 3:
		if dataLen < 10 {
			err = invalidPES("PES_header_data_length too small")
			return
		}
		if h.PTS, err = parseTimestamp(b[9:14], 0x3); err != nil {
			return
		}
		if h.DTS, err = parseTimestamp(b[14:19], 0x1); err != nil {
			return
		}
	case 1:
		err = invalidPES("forbidden PTS_DTS_flags")
		return
	}
	if length == 0 {
		h.Unbounded = true
		payloadLen = -1
		return
	}
	payloadLen = length - 3 - dataLen
	if payloadLen < 0 {
		err = invalidPES("PES_packet_length too small")
	}
	return
}

// parseTimestamp decodes a 5-byte PTS or DTS field with the given 4-bit prefix.
func parseTimestamp(b []byte, prefix uint8) (t Timestamp, err error) {
	if b[0]>>4 != prefix || b[0]&0x01 == 0 || b[2]&0x01 == 0 || b[4]&0x01 == 0 {
		t = NoTimestamp
		err = invalidPES("invalid time stamp")
		return
	}
	t = Timestamp(int64(b[0]>>1&0x07)<<30 | int64(b[1])<<22 | int64(b[2]>>1)<<15 | int64(b[3])<<7 | int64(b[4]>>1))
	return
}

// appendTimestamp encodes a 5-byte PTS or DTS field with the given 4-bit prefix.
func appendTimestamp(dst []byte, prefix uint8, t Timestamp) (out []byte) {
	v := int64(t) & (timestampModulo - 1)
	out = append(dst,
		prefix<<4|byte(v>>30&0x07)<<1|0x01,
		byte(v>>22),
		byte(v>>15&0x7F)<<1|0x01,
		byte(v>>7),
		byte(v&0x7F)<<1|0x01,
	)
	return
}

// AppendPESHeader appends the serialized header of a PES packet with
// payloadLen payload bytes to dst. Only PTS and DTS are written as optional
// fields; DTS is written only if it is valid and differs from PTS. If the PES
// packet is bounded and its length does not fit in 16 bits, a video stream_id
// falls back to an unbounded packet and any other fails with ErrPESTooLarge.
func AppendPESHeader(dst []byte, h PESHeader, payloadLen int) (out []byte, err error) {
	out = dst
	if !HasOptionalHeader(h.StreamID) {
		if payloadLen > 0xFFFF {
			err = pesTooLarge(payloadLen)
			return
		}
		out = append(out, 0, 0, 1, h.StreamID, byte(payloadLen>>8), byte(payloadLen))
		return
	}
	dataLen := 0
	flags := byte(0)
	switch {
	case h.PTS.Valid() && h.DTS.Valid() && h.DTS != h.PTS:
		dataLen = 10
		flags = 0xC0
	case h.PTS.Valid():
		dataLen = 5
		flags = 0x80
	}
	length := 0
	if !h.Unbounded {
		length = 3 + dataLen + payloadLen
		if length > 0xFFFF {
			if !isVideoStreamID(h.StreamID) {
				err = pesTooLarge(length)
				return
			}
			length = 0
		}
	}
	first := byte(0x80)
	if h.Priority {
		first |= 0x08
	}
	if h.DataAlignment {
		first |= 0x04
	}
	if h.Copyright {
		first |= 0x02
	}
	if h.Original {
		first |= 0x01
	}
	out = append(out, 0, 0, 1, h.StreamID, byte(length>>8), byte(length), first, flags, byte(dataLen))
	switch dataLen {
	case 5:
		out = appendTimestamp(out, 0x2, h.PTS)
	case 10:
		out = appendTimestamp(out, 0x3, h.PTS)
		out = appendTimestamp(out, 0x1, h.DTS)
	}
	return
}

// pesTooLarge builds an ErrPESTooLarge error.
func pesTooLarge(length int) (err error) {
	err = errors.Join(tsferrors.ErrPESTooLarge, fmt.Errorf("%d bytes do not fit PES_packet_length", length))
	return
}

// PES is a PES packet to be written by an Emitter.
type PES struct {
	// Continuation writes Payload without a PES header and without
	// payload_unit_start_indicator, as further data of the PES packet in
	// front of it on the PID; Header and RawHeader are ignored. Use it to
	// replace a Unit that has Continuation set, or to pass on the bytes of a
	// unit with HeaderLost without inventing a PES start. When it follows
	// another PES in the same call, the PES_packet_length of that one covers
	// it. A continuation with an empty Payload writes nothing.
	Continuation bool
	// Header is the PES header to write. Copy Unit.Header to keep the original
	// time stamps and flags. It is ignored if RawHeader is set.
	Header PESHeader
	// RawHeader, if not nil, is a complete PES header that is written verbatim
	// instead of Header; set it to Unit.RawHeader to preserve every optional
	// field and stuffing byte of the original. Only PES_packet_length is
	// patched to match Payload when the header is bounded.
	RawHeader []byte
	// Payload is the elementary stream data. The Emitter copies it.
	Payload []byte
	// RandomAccess sets the random_access_indicator on the first packet.
	RandomAccess bool
	// Breaks lists ascending offsets into Payload (0 < offset < len(Payload))
	// at which data is known to be missing. The packetizer starts a new
	// transport packet at each of them and skips one continuity_counter
	// value, so that downstream demultiplexers still see the loss at that
	// position. Offsets out of range or out of order are ignored.
	Breaks []int
}

// appendHeader appends the PES header of p, patching the length of a raw
// header. extra is the number of payload bytes that follow outside of p.
func (p *PES) appendHeader(dst []byte, extra int) (out []byte, err error) {
	payloadLen := len(p.Payload) + extra
	if p.RawHeader == nil {
		out, err = AppendPESHeader(dst, p.Header, payloadLen)
		return
	}
	out = dst
	raw := p.RawHeader
	if len(raw) < 6 || raw[0] != 0 || raw[1] != 0 || raw[2] != 1 {
		err = invalidPES("invalid raw header")
		return
	}
	start := len(out)
	out = append(out, raw...)
	if raw[4] == 0 && raw[5] == 0 && HasOptionalHeader(raw[3]) {
		return
	}
	length := len(raw) - 6 + payloadLen
	if length > 0xFFFF {
		if !isVideoStreamID(raw[3]) {
			out = out[:start]
			err = pesTooLarge(length)
			return
		}
		length = 0
	}
	out[start+4] = byte(length >> 8)
	out[start+5] = byte(length)
	return
}
