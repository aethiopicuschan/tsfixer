package audio_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/audio"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

const (
	testPMTPID    uint16 = 0x1F0
	testPCRPID    uint16 = 0x1FF
	testVideoPID  uint16 = 0x100
	testAudioPID  uint16 = 0x110
	testSecondPID uint16 = 0x111
	// testBasePTS is the PTS of the first frame of the synthetic streams.
	testBasePTS = 900000
	// testFullness is the adts_buffer_fullness of the synthetic frames.
	testFullness = 0x155
	// testStereo holds the constant header bits of MPEG-2 AAC-LC at 48 kHz
	// in stereo with a CRC.
	testStereo uint32 = 0xFFF84C8
	// testPair is the start of a raw data block that begins with a channel
	// pair with element_instance_tag 0.
	testPair byte = 0x21
)

// testFixed returns the constant header bits of an MPEG-2 AAC-LC stream.
func testFixed(protectionAbsent uint32, samplingIndex uint32, channels uint32) (fixed uint32) {
	fixed = 0xFFF<<16 | 1<<15 | protectionAbsent<<12 | 1<<10 | samplingIndex<<6 | channels<<2
	return
}

// testFrame returns a synthetic ADTS frame of the given size. Its header is
// valid; the rest is a pattern without any syncword that depends on seed, so
// the frame cannot be decoded but can be told apart from every other frame.
// first is the first byte of the raw data block.
func testFrame(fixed uint32, first byte, seed int, size int) (frame []byte) {
	frame = make([]byte, size)
	frame[0] = byte(fixed >> 20)
	frame[1] = byte(fixed >> 12)
	frame[2] = byte(fixed >> 4)
	frame[3] = byte(fixed<<4) | byte(size>>11&0x03)
	frame[4] = byte(size >> 3)
	frame[5] = byte(size&0x07)<<5 | testFullness>>6
	frame[6] = testFullness & 0x3F << 2
	for i := 7; i < size; i++ {
		frame[i] = byte(seed*37+i*11+i/128) & 0x7F
	}
	header := 7
	if fixed>>12&1 == 0 {
		header = 9
	}
	frame[header] = first
	return
}

// testProtected returns a synthetic stereo frame like testFrame whose CRC
// is correct for a channel pair whose second individual_channel_stream
// starts second bits into the raw data block.
func testProtected(seed int, size int, second int) (frame []byte) {
	frame = testFrame(testStereo, testPair, seed, size)
	testSign(frame, second)
	return
}

// testSign writes the CRC of a frame with a single element whose second
// individual_channel_stream, if second is not 0, starts second bits into
// the raw data block.
func testSign(frame []byte, second int) {
	raw := frame[9:]
	crc := audio.CRC16(0xFFFF, frame, 0, 56)
	crc = audio.CRC16(crc, raw, 3, 192)
	if second > 0 {
		crc = audio.CRC16(crc, raw, second, 128)
	}
	frame[7], frame[8] = byte(crc>>8), byte(crc)
}

// testSilent returns the silent frame the fixers generate in place of frame.
func testSilent(t *testing.T, frame []byte) (silent []byte) {
	t.Helper()
	header, ok := audio.ParseADTSHeader(frame)
	if !assert.True(t, ok) {
		return
	}
	first := frame[header.HeaderSize]
	silent, ok = audio.SilentFrame(header.Fixed, header.Fullness, first>>5<<4|first>>1&0x0F)
	assert.True(t, ok)
	return
}

// layout describes a synthetic transport stream with one program: a PCR
// PID, a stand-in for the video and one or two ADTS audio streams.
type layout struct {
	// frames is the number of audio frames.
	frames int
	// frame returns the i-th frame; nil means stereo frames of varying size.
	frame func(i int) []byte
	// pts returns the PTS of the i-th frame; nil means 48 kHz from testBasePTS.
	pts func(i int) ts.Timestamp
	// pesSize is the payload size of a PES packet that is cut regardless of
	// the frames; 0 puts perPES frames into each PES packet.
	pesSize int
	// perPES is the number of frames in a PES packet; 0 means one.
	perPES int
	// clock returns the PCR in front of the i-th PES packet; nil means a
	// clock that runs evenly.
	clock func(i int) ts.PCR
	// lead is the number of bytes missing at the start of the elementary
	// stream when pesSize is set, so that it starts in the middle of a frame.
	lead int
	// cut is the number of bytes missing at the end of the elementary
	// stream when pesSize is set, so that it ends in the middle of a frame.
	cut int
	// second adds a second audio stream with frames of its own.
	second bool
}

// stream is a synthetic transport stream and what the tests need to know about it.
type stream struct {
	data []byte
	// frames and pts describe the frames of testAudioPID.
	frames [][]byte
	pts    []ts.Timestamp
	// pes lists the first and the last packet of every PES packet of testAudioPID.
	pes [][2]int
	// offsets lists the offset of every frame in the elementary stream
	// (negative for a frame whose start was cut off).
	offsets []int
}

// build creates the stream l describes.
func (l layout) build() (s stream) {
	streams := []ts.Stream{
		{PID: testVideoPID, Type: ts.StreamTypeMPEG2Video},
		{PID: testAudioPID, Type: ts.StreamTypeAACADTS},
	}
	if l.second {
		streams = append(streams, ts.Stream{PID: testSecondPID, Type: ts.StreamTypeAACADTS})
	}
	b := tstest.NewBuilder().AddProgram(ts.Program{Number: 1, PMTPID: testPMTPID, PCRPID: testPCRPID, Streams: streams})
	b.PSI()
	var es []byte
	for i := range l.frames {
		frame := testFrame(testStereo, testPair, i, 300+i*53%150)
		if l.frame != nil {
			frame = l.frame(i)
		}
		pts := ts.Timestamp(testBasePTS + 1920*i)
		if l.pts != nil {
			pts = l.pts(i)
		}
		s.frames = append(s.frames, frame)
		s.pts = append(s.pts, pts)
		s.offsets = append(s.offsets, len(es)-l.lead)
		es = append(es, frame...)
	}
	// packets lists the payload and the PTS of every audio PES packet.
	type packet struct {
		payload []byte
		pts     ts.Timestamp
	}
	var packets []packet
	if l.pesSize == 0 {
		step := max(l.perPES, 1)
		for i := 0; i < len(s.frames); i += step {
			packets = append(packets, packet{payload: bytes.Join(s.frames[i:min(i+step, len(s.frames))], nil), pts: s.pts[i]})
		}
	} else {
		es = es[l.lead : len(es)-l.cut]
		for start := 0; start < len(es); start += l.pesSize {
			p := packet{payload: es[start:min(start+l.pesSize, len(es))], pts: ts.NoTimestamp}
			for i, offset := range s.offsets {
				if offset >= start && offset < start+l.pesSize {
					p.pts = s.pts[i]
					break
				}
			}
			packets = append(packets, p)
		}
	}
	for i, p := range packets {
		pcr := ts.PCR(27000000 + 576000*i)
		if l.clock != nil {
			pcr = l.clock(i)
		}
		b.PCR(testPCRPID, pcr)
		b.PES(testVideoPID, ts.PES{
			Header:  ts.PESHeader{StreamID: 0xE0, PTS: ts.Timestamp(testBasePTS + 1920*i), DTS: ts.NoTimestamp, Unbounded: true},
			Payload: bytes.Repeat([]byte{byte(i), 0x55}, 200),
		})
		header := ts.PESHeader{StreamID: 0xC0, PTS: p.pts, DTS: ts.NoTimestamp, DataAlignment: l.pesSize == 0}
		first, last := b.PES(testAudioPID, ts.PES{Header: header, Payload: p.payload})
		s.pes = append(s.pes, [2]int{first, last})
		if l.second {
			header.StreamID = 0xC1
			b.PES(testSecondPID, ts.PES{Header: header, Payload: testFrame(testStereo, testPair, 1000+i, 280+i*31%100)})
		}
	}
	s.data = b.Bytes()
	return
}

// packetsOf returns the packet indices of the given audio PES packets.
func (s stream) packetsOf(numbers ...int) (indices []int) {
	for _, n := range numbers {
		for i := s.pes[n][0]; i <= s.pes[n][1]; i++ {
			indices = append(indices, i)
		}
	}
	return
}

// lost returns for every frame whether one of the given packets carries
// some of its bytes.
func (s stream) lost(indices ...int) (lost []bool) {
	lost = make([]bool, len(s.frames))
	// starts lists the offset of every PES packet in the elementary stream.
	var starts []int
	total := 0
	spans := tstest.Spans(s.data, testAudioPID)
	for _, span := range spans {
		if span.PES == len(starts) {
			starts = append(starts, total)
		}
		total += span.Len
	}
	for _, span := range spans {
		for _, index := range indices {
			if span.Packet != index {
				continue
			}
			from := starts[span.PES] + span.Offset
			for i, offset := range s.offsets {
				if offset < from+span.Len && offset+len(s.frames[i]) > from {
					lost[i] = true
				}
			}
		}
	}
	return
}

// want is a frame the tests expect in the output.
type want struct {
	data []byte
	pts  ts.Timestamp
}

// concealed returns the frames a fixer has to produce when the frames
// marked in lost are damaged: every frame of the stream at its own PTS, the
// lost ones silent, or, with repeat, as a copy of the frame in front of
// them where a single frame is lost between two intact frames. Frames whose
// start was cut off are left out.
func (s stream) concealed(t *testing.T, lost []bool, repeat bool) (frames []want) {
	t.Helper()
	for i, frame := range s.frames {
		if s.offsets[i] < 0 {
			continue
		}
		w := want{data: frame, pts: s.pts[i]}
		if lost[i] {
			// The silent frame takes the configuration of the next intact frame.
			next := i
			for next < len(s.frames)-1 && lost[next] {
				next++
			}
			w.data = testSilent(t, s.frames[next])
			if repeat && i > 0 && i < len(s.frames)-1 && !lost[i-1] && !lost[i+1] {
				w.data = s.frames[i-1]
			}
		}
		frames = append(frames, w)
	}
	return
}

// fix runs fixer over data.
func fix(t *testing.T, fixer types.Fixer, data []byte) (out []byte) {
	t.Helper()
	output, err := fixer.Fix(bytes.NewReader(data))
	assert.NoError(t, err)
	if !assert.NotNil(t, output) {
		return
	}
	out, err = io.ReadAll(output)
	assert.NoError(t, err)
	return
}

// framesOf parses the elementary stream of pid in data as an unbroken chain
// of ADTS frames, starting skip bytes into it, and returns them with the PTS
// of those that are the first frame starting in a PES packet. It fails the
// test if a PES packet is damaged or inconsistent, if the frames do not
// chain, or if a PES packet in which a frame starts has no PTS. Bytes of an
// incomplete frame at the very end are ignored. marked tells that the output
// is expected to show a loss in its continuity counters.
func framesOf(t *testing.T, data []byte, pid uint16, skip int, marked bool) (frames []want) {
	t.Helper()
	units, err := tstest.UnitsOf(data, pid)
	assert.NoError(t, err)
	var es []byte
	var starts []int
	for i, u := range units {
		if !marked {
			assert.False(t, u.Damaged(), "unit %d is damaged", i)
			assert.Zero(t, u.LostBefore, "loss in front of unit %d", i)
		}
		// The last PES packet may be cut by the end of the stream.
		if i < len(units)-1 || len(u.Payload) > u.DeclaredLength {
			assert.Equal(t, len(u.Payload), u.DeclaredLength, "PES_packet_length of unit %d", i)
		}
		starts = append(starts, len(es))
		es = append(es, u.Payload...)
	}
	unit := 0
	for pos := skip; pos+7 <= len(es); {
		header, ok := audio.ParseADTSHeader(es[pos:])
		if !assert.True(t, ok, "no frame at offset %d", pos) {
			return
		}
		if pos+header.Length > len(es) {
			break
		}
		frame := want{data: es[pos : pos+header.Length], pts: ts.NoTimestamp}
		// The first frame starting in a unit takes its PTS; a unit in which
		// no frame starts must not have one.
		for ; unit < len(units) && starts[unit] <= pos; unit++ {
			if unit+1 < len(units) && starts[unit+1] <= pos {
				assert.False(t, units[unit].Header.PTS.Valid(), "unit %d has a PTS but no frame start", unit)
				continue
			}
			frame.pts = units[unit].Header.PTS
			assert.True(t, frame.pts.Valid(), "unit %d has no PTS", unit)
		}
		frames = append(frames, frame)
		pos += header.Length
	}
	return
}

// assertFrames compares the frames of pid in data with the expected ones.
// A frame that is not the first of its PES packet has no PTS of its own.
func assertFrames(t *testing.T, expected []want, data []byte, pid uint16, skip int, marked bool) {
	t.Helper()
	got := framesOf(t, data, pid, skip, marked)
	if !assert.Len(t, got, len(expected)) {
		return
	}
	for i := range expected {
		assert.Equal(t, expected[i].data, got[i].data, "frame %d", i)
		if got[i].pts.Valid() {
			assert.Equal(t, expected[i].pts, got[i].pts, "PTS of frame %d", i)
		}
	}
	assert.True(t, got[0].pts.Valid(), "first frame has no PTS")
}

// lossesOf returns the number of continuity errors on pid in data.
func lossesOf(data []byte, pid uint16) (n int) {
	for _, loss := range tstest.ContinuityErrors(data) {
		if loss.PID == pid {
			n++
		}
	}
	return
}

// duplicatesOf returns the number of packets of pid in data that repeat
// the packet of that PID in front of them.
func duplicatesOf(data []byte, pid uint16) (n int) {
	var previous []byte
	packets := tstest.Split(data)
	for _, index := range tstest.PacketsOf(data, pid) {
		if bytes.Equal(previous, packets[index]) {
			n++
		}
		previous = packets[index]
	}
	return
}

// repeats reports whether fixer repeats a single lost frame of a stream whose
// frames are not fit for a fade, as those of testFrame are.
func repeats(fixer types.Fixer) (ok bool) {
	ok = fixer.Name() == "repeat" || fixer.Name() == "auto"
	return
}
