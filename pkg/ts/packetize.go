package ts

// minPESStart is the smallest payload capacity in which a PES packet may
// start, so that a PES header with PTS and DTS is never split.
const minPESStart = 19

// ccOut numbers the continuity counters of written packets.
type ccOut struct {
	// last is the counter of the last packet written with a payload, or -1.
	last int
	// skip makes the next packet with a payload skip one value.
	skip bool
}

// payload returns the counter for the next packet with a payload.
func (c *ccOut) payload() (cc uint8) {
	cc = uint8(c.last+1) & 0x0F
	if c.skip {
		cc = (cc + 1) & 0x0F
		c.skip = false
	}
	c.last = int(cc)
	return
}

// adaptation returns the counter for a packet without a payload.
func (c *ccOut) adaptation() (cc uint8) {
	cc = uint8(c.last) & 0x0F
	return
}

// target is the destination of one packet to write.
type target struct {
	// dst is the PacketSize bytes to fill.
	dst []byte
	// keep is the adaptation field content (flags and optional fields) that
	// must be preserved, or nil. It must not alias dst.
	keep []byte
	// priority is the transport_priority bit to write.
	priority bool
}

// capacity returns the number of payload bytes that fit in a packet which
// keeps keepLen adaptation field bytes and optionally sets random_access_indicator.
func capacity(keepLen int, randomAccess bool) (n int) {
	if keepLen == 0 && !randomAccess {
		n = maxPayload
		return
	}
	n = maxPayload - 1 - max(keepLen, 1)
	return
}

// writePacketHeader writes the header and adaptation field of a packet that
// carries n payload bytes and returns the offset of the payload.
func writePacketHeader(tg target, pid uint16, pusi bool, cc uint8, randomAccess bool, n int) (offset int) {
	dst := tg.dst
	writePrefix(tg, pid, pusi)
	if n == maxPayload {
		dst[3] = 0x10 | cc
		offset = 4
		return
	}
	dst[3] = 0x30 | cc
	length := maxPayload - 1 - n
	dst[4] = byte(length)
	offset = 5 + length
	if length > 0 {
		writeAdaptation(dst[5:offset], tg.keep, randomAccess)
	}
	return
}

// writeAdaptationOnly writes a packet without payload that carries tg.keep.
func writeAdaptationOnly(tg target, pid uint16, cc uint8) {
	writePrefix(tg, pid, false)
	tg.dst[3] = 0x20 | cc
	tg.dst[4] = maxPayload - 1
	writeAdaptation(tg.dst[5:PacketSize], tg.keep, false)
}

// writePrefix writes the first three bytes of a packet.
func writePrefix(tg target, pid uint16, pusi bool) {
	tg.dst[0] = SyncByte
	tg.dst[1] = byte(pid >> 8 & 0x1F)
	if pusi {
		tg.dst[1] |= 0x40
	}
	if tg.priority {
		tg.dst[1] |= 0x20
	}
	tg.dst[2] = byte(pid)
}

// writeAdaptation fills an adaptation field (from the flags byte on) with the
// kept content and stuffing.
func writeAdaptation(field []byte, keep []byte, randomAccess bool) {
	n := 1
	field[0] = 0
	if len(keep) > 0 {
		n = copy(field, keep)
		field[0] &^= afRandomAccess | afESPriority
	}
	if randomAccess {
		field[0] |= afRandomAccess
	}
	for i := n; i < len(field); i++ {
		field[i] = 0xFF
	}
}

// packetize splits pes into transport packets. headers holds the serialized
// PES headers back to back and ends[i] is the end of the header of pes[i].
// next supplies the destination of each packet in order.
func packetize(pid uint16, pes []PES, headers []byte, ends []int, cc *ccOut, next func() target) {
	headerStart := 0
	for i := range pes {
		p := &pes[i]
		header := headers[headerStart:ends[i]]
		headerStart = ends[i]
		if p.Continuation && len(p.Payload) == 0 {
			continue
		}
		start, first := 0, true
		emit := func(end int) {
			if first {
				writeChunk(pid, header, p.Payload[:end], !p.Continuation, p.RandomAccess, cc, next)
			} else {
				cc.skip = true
				writeChunk(pid, nil, p.Payload[start:end], false, false, cc, next)
			}
			start, first = end, false
		}
		for _, offset := range p.Breaks {
			if offset > start && offset < len(p.Payload) {
				emit(offset)
			}
		}
		emit(len(p.Payload))
	}
}

// writeChunk writes header followed by data into consecutive packets and pads
// the last one. pusi marks the first packet as the start of a PES packet.
func writeChunk(pid uint16, header []byte, data []byte, pusi bool, randomAccess bool, cc *ccOut, next func() target) {
	for first := true; first || len(header)+len(data) > 0; {
		tg := next()
		start := first && pusi
		room := capacity(len(tg.keep), first && randomAccess)
		if room < 1 || (start && room < minPESStart) {
			writeAdaptationOnly(tg, pid, cc.adaptation())
			continue
		}
		n := min(room, len(header)+len(data))
		offset := writePacketHeader(tg, pid, start, cc.payload(), first && randomAccess, n)
		k := copy(tg.dst[offset:], header)
		header = header[k:]
		k = copy(tg.dst[offset+k:], data)
		data = data[k:]
		first = false
	}
}

// appendHeaders serializes the PES headers of pes back to back; a
// continuation has none. remainder is the number of payload bytes that
// follow outside of pes for the last PES packet started in it.
func appendHeaders(headers []byte, ends []int, pes []PES, remainder int) (outHeaders []byte, outEnds []int, err error) {
	outHeaders, outEnds = headers[:0], ends[:0]
	last := -1
	for i := range pes {
		if !pes[i].Continuation {
			last = i
		}
	}
	for i := range pes {
		extra := 0
		for j := i + 1; j < len(pes) && pes[j].Continuation; j++ {
			extra += len(pes[j].Payload)
		}
		if i == last {
			extra += remainder
		}
		if pes[i].Continuation {
			outEnds = append(outEnds, len(outHeaders))
			continue
		}
		if outHeaders, err = pes[i].appendHeader(outHeaders, extra); err != nil {
			return
		}
		outEnds = append(outEnds, len(outHeaders))
	}
	return
}

// AppendPackets packetizes pes into 188-byte transport packets on pid and
// appends them to dst. cc is the continuity_counter of the first packet; next
// is the value to continue with. Every PES packet starts in a new transport
// packet and the last packet of each is padded with adaptation field
// stuffing; a PES with Continuation set goes on without a header and without
// payload_unit_start_indicator. This is the packetizer used by Emitter for inserted packets.
func AppendPackets(dst []byte, pid uint16, cc uint8, pes ...PES) (out []byte, next uint8, err error) {
	out, next = dst, cc
	headers, ends, err := appendHeaders(nil, nil, pes, 0)
	if err != nil {
		return
	}
	counter := ccOut{last: int((cc - 1) & 0x0F)}
	packetize(pid, pes, headers, ends, &counter, func() (tg target) {
		out = append(out, make([]byte, PacketSize)...)
		tg.dst = out[len(out)-PacketSize:]
		return
	})
	next = uint8(counter.last+1) & 0x0F
	return
}

// PacketCount returns how many transport packets pes occupies when packetized
// into fresh packets (see AppendPackets), or 0 if a header cannot be built.
// Emitter.Replace may need more when it reuses packets that carry a PCR.
func PacketCount(pes ...PES) (n int) {
	headers, ends, err := appendHeaders(nil, nil, pes, 0)
	if err != nil {
		return
	}
	var scratch [PacketSize]byte
	counter := ccOut{last: -1}
	packetize(0, pes, headers, ends, &counter, func() (tg target) {
		n++
		tg.dst = scratch[:]
		return
	})
	return
}
