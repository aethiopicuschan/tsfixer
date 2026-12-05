package audio

const (
	// adtsHeaderSize is the size of an ADTS header without the CRC.
	adtsHeaderSize = 7
	// adtsCRCSize is the size of the CRC that follows the header when protection_absent is 0.
	adtsCRCSize = 2
	// samplesPerFrame is the number of samples of a raw data block.
	samplesPerFrame = 1024
	// ticksPerSecond is the resolution of a PTS.
	ticksPerSecond = 90000
	// adtsElementBits is the number of leading bits of a channel element the CRC covers.
	adtsElementBits = 192
	// adtsSecondStreamBits is the number of leading bits of the second
	// individual_channel_stream of a channel pair the CRC covers.
	adtsSecondStreamBits = 128
	// adtsStreamMask selects the bits of adtsHeader.fixed that describe how
	// the stream is coded: everything but private_bit, original_copy and home.
	adtsStreamMask uint32 = (1<<28 - 1) &^ (1<<5 | 1<<1 | 1<<0)
)

// Syntactic element identifiers (id_syn_ele) of a raw data block.
const (
	elementSCE uint8 = 0
	elementCPE uint8 = 1
	elementLFE uint8 = 3
	elementFIL uint8 = 6
	elementEND uint8 = 7
)

// adtsSamplingRates maps sampling_frequency_index to Hz; zero marks a reserved index.
var adtsSamplingRates = [16]int64{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}

// adtsHeader holds the fields of an ADTS header the fixers need.
type adtsHeader struct {
	// fixed holds the first 28 bits of the header, from the syncword up to
	// home. They do not change from frame to frame unless the configuration
	// of the stream changes.
	fixed uint32
	// length is aac_frame_length, the size of the frame including the header.
	length int
	// fullness is adts_buffer_fullness.
	fullness uint16
	// blocks is number_of_raw_data_blocks_in_frame.
	blocks uint8
}

// parseADTSHeader parses the ADTS header at the start of b, which must hold
// at least adtsHeaderSize bytes. ok is false if b does not start with a
// plausible header. A frame with more than one raw data block is not
// accepted: such a stream is not understood and therefore never modified.
func parseADTSHeader(b []byte) (h adtsHeader, ok bool) {
	if len(b) < adtsHeaderSize || b[0] != 0xFF || b[1]&0xF6 != 0xF0 {
		return
	}
	h.fixed = uint32(b[0])<<20 | uint32(b[1])<<12 | uint32(b[2])<<4 | uint32(b[3])>>4
	h.length = int(b[3]&0x03)<<11 | int(b[4])<<3 | int(b[5])>>5
	h.fullness = uint16(b[5]&0x1F)<<6 | uint16(b[6])>>2
	h.blocks = b[6] & 0x03
	ok = h.samplingRate() != 0 && h.length > h.headerSize() && h.blocks == 0
	return
}

// isADTSSync reports whether b, which may be shorter than a header, can be
// the start of an ADTS header.
func isADTSSync(b []byte) (ok bool) {
	ok = (len(b) < 1 || b[0] == 0xFF) && (len(b) < 2 || b[1]&0xF6 == 0xF0)
	return
}

// sameStream reports whether o can follow h in the same stream without a
// change of configuration.
func (h adtsHeader) sameStream(o adtsHeader) (ok bool) {
	ok = (h.fixed^o.fixed)&adtsStreamMask == 0
	return
}

// protectionAbsent reports whether the frame carries no CRC.
func (h adtsHeader) protectionAbsent() (absent bool) {
	absent = h.fixed>>12&1 != 0
	return
}

// samplingRate returns the sampling rate in Hz, or 0 for a reserved index.
func (h adtsHeader) samplingRate() (rate int64) {
	rate = adtsSamplingRates[h.fixed>>6&0x0F]
	return
}

// channelConfiguration returns channel_configuration.
func (h adtsHeader) channelConfiguration() (configuration uint8) {
	configuration = uint8(h.fixed >> 2 & 0x07)
	return
}

// headerSize returns the number of bytes in front of the raw data block.
func (h adtsHeader) headerSize() (n int) {
	n = adtsHeaderSize
	if !h.protectionAbsent() {
		n += adtsCRCSize
	}
	return
}

// frameTicks returns the duration of n frames at the given sampling rate in
// 90 kHz ticks, rounded to the nearest tick. n may be negative.
func frameTicks(n int64, rate int64) (ticks int64) {
	if n < 0 {
		ticks = -frameTicks(-n, rate)
		return
	}
	ticks = (n*samplesPerFrame*ticksPerSecond + rate/2) / rate
	return
}

// crc16 feeds n bits of data, starting at bit offset from, into the CRC of
// ISO/IEC 11172-3 (polynomial 0x8005, most significant bit first). Bits
// beyond the end of data count as zero, which is the padding ADTS asks for.
func crc16(crc uint16, data []byte, from int, n int) (out uint16) {
	out = crc
	for i := from; i < from+n; i++ {
		var bit uint16
		if i>>3 < len(data) {
			bit = uint16(data[i>>3]>>(7-i&7)) & 1
		}
		top := out >> 15
		out <<= 1
		if top != bit {
			out ^= 0x8005
		}
	}
	return
}

// crcLead is what the leading bit of a run of adtsSecondStreamBits bits
// contributes to its CRC.
var crcLead = crc16(0, []byte{0x80}, 0, adtsSecondStreamBits)

// bitsAt returns the n bits of data from bit offset from on as a number.
// Bits beyond the end of data count as zero.
func bitsAt(data []byte, from int, n int) (v int) {
	for i := from; i < from+n; i++ {
		v <<= 1
		if i>>3 < len(data) {
			v |= int(data[i>>3]>>(7-i&7)) & 1
		}
	}
	return
}

// endsBlock reports whether a raw data block can end at bit offset from:
// only fill elements and the terminator follow, up to the last byte of raw.
func endsBlock(raw []byte, from int) (ok bool) {
	bits := len(raw) * 8
	for from+3 <= bits {
		id := uint8(bitsAt(raw, from, 3))
		from += 3
		if id == elementEND {
			ok = (from+7)/8*8 == bits
			return
		}
		if id != elementFIL || from+4 > bits {
			return
		}
		count := bitsAt(raw, from, 4)
		from += 4
		if count == 15 {
			if from+8 > bits {
				return
			}
			count += bitsAt(raw, from, 8) - 1
			from += 8
		}
		from += 8 * count
	}
	return
}

// crcExplained reports whether the CRC of frame, a complete ADTS frame with
// the given header, fits its content. known is false if that cannot be told:
// the frame has no CRC, or its layout is not a single channel element (mono)
// or a single channel pair (stereo).
//
// The CRC of a channel pair covers the first bits of its second
// individual_channel_stream, and finding that needs a decoder for the
// Huffman coded data of the first one. Instead, every position is tried: the
// CRC is explained if any position of the second stream yields it. A frame
// with altered bits in the protected parts is thereby still taken for intact
// in a few cases of a hundred (one position in 65536 fits by chance, and a
// frame has some thousand of them), and bits outside the protected parts
// (the header, 192 bits of the element and 128 bits of the second stream)
// are not checked by the CRC at all.
func crcExplained(frame []byte, header adtsHeader) (explained bool, known bool) {
	if header.protectionAbsent() || len(frame) <= header.headerSize() {
		return
	}
	raw := frame[header.headerSize():]
	bits := len(raw) * 8
	id := raw[0] >> 5
	pair := false
	switch {
	case header.channelConfiguration() == 1 && id == elementSCE:
	case header.channelConfiguration() == 2 && id == elementCPE:
		pair = true
	default:
		return
	}
	known = true
	want := uint16(frame[adtsHeaderSize])<<8 | uint16(frame[adtsHeaderSize+1])
	start := crc16(0xFFFF, frame, 0, adtsHeaderSize*8)
	// first is the bit offset of the element behind its id_syn_ele.
	const first = 3
	long := crc16(start, raw, first, adtsElementBits)
	// element returns the CRC behind an element that ends at bit offset end.
	element := func(end int) (crc uint16) {
		crc = long
		if n := end - first; n < adtsElementBits {
			crc = crc16(start, raw, first, n)
			crc = crc16(crc, nil, 0, adtsElementBits-n)
		}
		return
	}
	if !pair {
		explained = long == want
		for end := first; !explained && end < first+adtsElementBits && end+3 <= bits; end++ {
			explained = endsBlock(raw, end) && element(end) == want
		}
		return
	}
	// A second stream of full length: its CRC is that of the bits alone,
	// which follows from the one of the position in front of it, combined
	// with what the element in front of it leaves when zero bits follow.
	target := want ^ crc16(long, nil, 0, adtsSecondStreamBits)
	window := crc16(0, raw, first, adtsSecondStreamBits)
	for at := first; at+adtsSecondStreamBits <= bits; at++ {
		if window == target {
			explained = true
			return
		}
		if bitsAt(raw, at, 1) != 0 {
			window ^= crcLead
		}
		window = crc16(window, raw, at+adtsSecondStreamBits, 1)
	}
	// A second stream that ends with the element before it is that long.
	for end := first; end+3 <= bits; end++ {
		if !endsBlock(raw, end) {
			continue
		}
		crc := element(end)
		for at := max(end-adtsSecondStreamBits+1, first); at < end; at++ {
			c := crc16(crc, raw, at, end-at)
			if crc16(c, nil, 0, adtsSecondStreamBits-(end-at)) == want {
				explained = true
				return
			}
		}
	}
	return
}

// bitWriter appends bit fields to a byte slice, most significant bit first.
type bitWriter struct {
	data []byte
	bits int
}

// write appends the n low bits of v.
func (w *bitWriter) write(v uint32, n int) {
	for i := n - 1; i >= 0; i-- {
		if w.bits&7 == 0 {
			w.data = append(w.data, 0)
		}
		w.data[w.bits>>3] |= byte(v>>i&1) << (7 - w.bits&7)
		w.bits++
	}
}

// frameConfig describes the configuration of a frame as far as it matters
// for building a silent frame that can stand in for it.
type frameConfig struct {
	// fixed is adtsHeader.fixed.
	fixed uint32
	// fullness is adts_buffer_fullness.
	fullness uint16
	// first holds the first 7 bits of the raw data block: id_syn_ele and
	// element_instance_tag of its first syntactic element.
	first uint8
}

// silentElements returns the syntactic elements (id_syn_ele << 4 | tag) of a
// silent raw data block for c. ok is false for a channel configuration whose
// elements are not known.
func (c frameConfig) silentElements() (elements []uint8, ok bool) {
	firstID, firstTag := c.first>>4, c.first&0x0F
	// A stream may number its first element as it likes; the tag is copied
	// from the reference frame where the layout has a single element.
	tag := func(id uint8) (t uint8) {
		if firstID == id {
			t = firstTag
		}
		return
	}
	sce := func(t uint8) uint8 { return elementSCE<<4 | t }
	cpe := func(t uint8) uint8 { return elementCPE<<4 | t }
	lfe := elementLFE << 4
	ok = true
	switch (adtsHeader{fixed: c.fixed}).channelConfiguration() {
	case 0:
		// Without a program_config_element the layout is unknown, except for
		// the dual mono of ARIB STD-B32, which is two single channel elements.
		ok = firstID == elementSCE && firstTag == 0
		elements = []uint8{sce(0), sce(1)}
	case 1:
		elements = []uint8{sce(tag(elementSCE))}
	case 2:
		elements = []uint8{cpe(tag(elementCPE))}
	case 3:
		elements = []uint8{sce(0), cpe(0)}
	case 4:
		elements = []uint8{sce(0), cpe(0), sce(1)}
	case 5:
		elements = []uint8{sce(0), cpe(0), cpe(1)}
	case 6:
		elements = []uint8{sce(0), cpe(0), cpe(1), lfe}
	case 7:
		elements = []uint8{sce(0), cpe(0), cpe(1), cpe(2), lfe}
	}
	return
}

// silentFrame builds a complete ADTS frame that decodes to silence and has
// the sampling rate, channel configuration, profile and protection of c.
// Every channel is coded with max_sfb = 0, so the frame carries no spectral
// data at all. ok is false if the channel configuration cannot be synthesized.
//
// With protection the CRC covers, in this order, the 56 header bits and for
// each element the first 192 bits behind id_syn_ele, followed for a channel
// pair by the first 128 bits of its second individual_channel_stream; what
// is shorter is padded with zero bits.
func silentFrame(c frameConfig) (frame []byte, ok bool) {
	elements, ok := c.silentElements()
	if !ok {
		return
	}
	header := adtsHeader{fixed: c.fixed}
	w := bitWriter{data: make([]byte, 0, 32)}
	w.write(c.fixed, 28)
	w.write(0, 2)  // copyright_identification_bit, copyright_identification_start
	w.write(0, 13) // aac_frame_length, patched below
	w.write(uint32(c.fullness), 11)
	w.write(0, 2) // number_of_raw_data_blocks_in_frame
	if !header.protectionAbsent() {
		w.write(0, 16) // crc_check, patched below
	}
	// regions lists the bit ranges the CRC covers: start, length and the
	// number of bits to feed.
	type region struct{ start, length, protect int }
	var regions []region
	// stream writes an individual_channel_stream without ics_info.
	stream := func() {
		w.write(0, 8) // global_gain
		w.write(0, 3) // pulse_data_present, tns_data_present, gain_control_data_present
	}
	// info writes ics_info: ics_reserved_bit, window_sequence (ONLY_LONG),
	// window_shape, max_sfb = 0 and predictor_data_present.
	info := func() { w.write(0, 11) }
	for _, element := range elements {
		id, tag := element>>4, element&0x0F
		w.write(uint32(id), 3)
		start := w.bits
		w.write(uint32(tag), 4)
		if id != elementCPE {
			w.write(0, 8) // global_gain
			info()
			w.write(0, 3) // pulse_data_present, tns_data_present, gain_control_data_present
			regions = append(regions, region{start: start, length: w.bits - start, protect: adtsElementBits})
			continue
		}
		w.write(1, 1) // common_window
		info()
		w.write(0, 2) // ms_mask_present
		stream()
		second := w.bits
		stream()
		regions = append(regions,
			region{start: start, length: w.bits - start, protect: adtsElementBits},
			region{start: second, length: w.bits - second, protect: adtsSecondStreamBits})
	}
	w.write(uint32(elementEND), 3)
	frame = w.data
	length := len(frame)
	frame[3] |= byte(length >> 11 & 0x03)
	frame[4] = byte(length >> 3)
	frame[5] |= byte(length&0x07) << 5
	if header.protectionAbsent() {
		return
	}
	crc := crc16(0xFFFF, frame, 0, adtsHeaderSize*8)
	for _, r := range regions {
		n := min(r.length, r.protect)
		crc = crc16(crc, frame, r.start, n)
		crc = crc16(crc, nil, 0, r.protect-n)
	}
	frame[adtsHeaderSize] = byte(crc >> 8)
	frame[adtsHeaderSize+1] = byte(crc)
	return
}
