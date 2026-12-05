package audio

// Limits of the concealment, exported for tests.
const (
	MaxFillTicks = maxFillTicks
)

// ADTSHeader is the parsed form of an ADTS header, exported for tests.
type ADTSHeader struct {
	Fixed             uint32
	Length            int
	Fullness          uint16
	ProtectionAbsent  bool
	SamplingRate      int64
	ChannelConfig     uint8
	HeaderSize        int
	RawDataBlockCount uint8
}

// ParseADTSHeader exposes parseADTSHeader.
func ParseADTSHeader(b []byte) (header ADTSHeader, ok bool) {
	h, ok := parseADTSHeader(b)
	if !ok {
		return
	}
	header = ADTSHeader{
		Fixed:             h.fixed,
		Length:            h.length,
		Fullness:          h.fullness,
		ProtectionAbsent:  h.protectionAbsent(),
		SamplingRate:      h.samplingRate(),
		ChannelConfig:     h.channelConfiguration(),
		HeaderSize:        h.headerSize(),
		RawDataBlockCount: h.blocks,
	}
	return
}

// FrameTicks exposes frameTicks.
func FrameTicks(n int64, rate int64) (ticks int64) {
	ticks = frameTicks(n, rate)
	return
}

// CRC16 exposes crc16.
func CRC16(crc uint16, data []byte, from int, n int) (out uint16) {
	out = crc16(crc, data, from, n)
	return
}

// SilentFrame exposes silentFrame. first holds id_syn_ele and
// element_instance_tag of the first element of the reference frame.
func SilentFrame(fixed uint32, fullness uint16, first uint8) (frame []byte, ok bool) {
	frame, ok = silentFrame(frameConfig{fixed: fixed, fullness: fullness, first: first})
	return
}

// CRCExplained exposes crcExplained for a complete ADTS frame.
func CRCExplained(frame []byte) (explained bool, known bool) {
	h, ok := parseADTSHeader(frame)
	if !ok {
		return
	}
	explained, known = crcExplained(frame, h)
	return
}
