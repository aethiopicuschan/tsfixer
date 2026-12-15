package audio_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/audio"
)

func TestParseADTSHeader(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name   string
		input  []byte
		wantOK bool
		want   audio.ADTSHeader
	}{
		{
			name:   "MPEG-2 LC 48 kHz stereo with CRC",
			input:  []byte{0xFF, 0xF8, 0x4C, 0xA0, 0x2F, 0x01, 0x64, 0x42, 0x15},
			wantOK: true,
			want: audio.ADTSHeader{
				Fixed: 0xFFF84CA, Length: 376, Fullness: 89, SamplingRate: 48000, ChannelConfig: 2, HeaderSize: 9,
			},
		},
		{
			name:   "MPEG-4 LC 44.1 kHz mono without CRC",
			input:  []byte{0xFF, 0xF1, 0x50, 0x40, 0x10, 0x1F, 0xFC},
			wantOK: true,
			want: audio.ADTSHeader{
				Fixed: 0xFFF1504, Length: 128, Fullness: 0x7FF, ProtectionAbsent: true, SamplingRate: 44100, ChannelConfig: 1, HeaderSize: 7,
			},
		},
		{
			name:   "5.1 at 32 kHz",
			input:  []byte{0xFF, 0xF8, 0x55, 0x80, 0x40, 0x00, 0x00},
			wantOK: true,
			want: audio.ADTSHeader{
				Fixed: 0xFFF8558, Length: 512, SamplingRate: 32000, ChannelConfig: 6, HeaderSize: 9,
			},
		},
		{name: "too short", input: []byte{0xFF, 0xF8, 0x4C, 0xA0, 0x2F, 0x01}},
		{name: "no syncword", input: []byte{0xFF, 0xE8, 0x4C, 0xA0, 0x2F, 0x01, 0x64}},
		{name: "layer is not zero", input: []byte{0xFF, 0xFA, 0x4C, 0xA0, 0x2F, 0x01, 0x64}},
		{name: "reserved sampling frequency", input: []byte{0xFF, 0xF8, 0x74, 0xA0, 0x2F, 0x01, 0x64}},
		{name: "frame not longer than its header", input: []byte{0xFF, 0xF8, 0x4C, 0xA0, 0x01, 0x21, 0x64}},
		{name: "several raw data blocks", input: []byte{0xFF, 0xF8, 0x4C, 0xA0, 0x2F, 0x01, 0x65}},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, ok := audio.ParseADTSHeader(tc.input)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestFrameTicks(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name string
		n    int64
		rate int64
		want int64
	}{
		{name: "48 kHz", n: 1, rate: 48000, want: 1920},
		{name: "48 kHz several frames", n: 469, rate: 48000, want: 900480},
		{name: "48 kHz backwards", n: -3, rate: 48000, want: -5760},
		{name: "32 kHz", n: 1, rate: 32000, want: 2880},
		{name: "24 kHz", n: 1, rate: 24000, want: 3840},
		{name: "44.1 kHz is rounded", n: 1, rate: 44100, want: 2090},
		{name: "44.1 kHz does not accumulate the rounding", n: 441, rate: 44100, want: 921600},
		{name: "44.1 kHz backwards", n: -1, rate: 44100, want: -2090},
		{name: "zero frames", n: 0, rate: 48000, want: 0},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, audio.FrameTicks(tc.n, tc.rate))
		})
	}
}

func TestCRC16(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name string
		crc  uint16
		data []byte
		from int
		n    int
		want uint16
	}{
		{name: "no bits", crc: 0xFFFF, data: []byte{0x12}, n: 0, want: 0xFFFF},
		// CRC-16/CMS check value: polynomial 0x8005, initial value 0xFFFF,
		// not reflected, no final XOR.
		{name: "check string", crc: 0xFFFF, data: []byte("123456789"), n: 72, want: 0xAEE7},
		{name: "bit offset", crc: 0xFFFF, data: shiftRight([]byte("123456789"), 6), from: 6, n: 72, want: 0xAEE7},
		{name: "continued", crc: audio.CRC16(0xFFFF, []byte("1234"), 0, 32), data: []byte("56789"), n: 40, want: 0xAEE7},
		{name: "bits beyond the data are zero", crc: 0xFFFF, data: []byte{0xA5}, n: 24, want: audio.CRC16(0xFFFF, []byte{0xA5, 0, 0}, 0, 24)},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, audio.CRC16(tc.crc, tc.data, tc.from, tc.n))
		})
	}
}

// shiftRight returns data moved n bits (n < 8) towards the end, one byte longer.
func shiftRight(data []byte, n uint) (out []byte) {
	out = make([]byte, len(data)+1)
	for i, b := range data {
		out[i] |= b >> n
		out[i+1] |= b << (8 - n)
	}
	return
}

func TestSilentFrame(t *testing.T) {
	t.Parallel()

	// fixed builds the constant header bits of an MPEG-2 AAC-LC stream.
	fixed := func(protectionAbsent uint32, samplingIndex uint32, channels uint32) uint32 {
		return 0xFFF<<16 | 1<<15 | protectionAbsent<<12 | 1<<10 | samplingIndex<<6 | channels<<2
	}
	const (
		sce = 0
		cpe = 1
		lfe = 3
	)
	type element struct {
		id  int
		tag int
	}

	testcases := []struct {
		name     string
		fixed    uint32
		fullness uint16
		first    uint8
		wantOK   bool
		wantSize int
		want     []element
		// wantBytes is the exact frame, where it is known.
		wantBytes []byte
	}{
		{
			// The CRC coverage was confirmed on frames of two broadcasters:
			// their own CRC values are reproduced with these rules.
			name: "stereo with CRC, tag of the stream", fixed: 0xFFF84CA, fullness: 95, first: cpe<<4 | 2,
			wantOK: true, wantSize: 15, want: []element{{cpe, 2}},
			wantBytes: []byte{0xFF, 0xF8, 0x4C, 0xA0, 0x01, 0xE1, 0x7C, 0x3A, 0xE4, 0x25, 0x00, 0x00, 0x00, 0x00, 0x1C},
		},
		{
			name: "stereo without CRC", fixed: fixed(1, 3, 2), fullness: 0x7FF, first: cpe << 4,
			wantOK: true, wantSize: 13, want: []element{{cpe, 0}},
			wantBytes: []byte{0xFF, 0xF9, 0x4C, 0x80, 0x01, 0xBF, 0xFC, 0x21, 0x00, 0x00, 0x00, 0x00, 0x1C},
		},
		{
			name: "stereo, first element is not a pair", fixed: fixed(0, 3, 2), first: sce<<4 | 5,
			wantOK: true, wantSize: 15, want: []element{{cpe, 0}},
		},
		{
			name: "mono", fixed: fixed(0, 3, 1), fullness: 0x123, first: sce<<4 | 3,
			wantOK: true, wantSize: 13, want: []element{{sce, 3}},
		},
		{
			name: "mono without CRC", fixed: fixed(1, 4, 1), first: sce << 4,
			wantOK: true, wantSize: 11, want: []element{{sce, 0}},
		},
		{
			name: "dual mono", fixed: fixed(0, 3, 0), first: sce << 4,
			wantOK: true, wantSize: 17, want: []element{{sce, 0}, {sce, 1}},
		},
		{name: "unknown layout starting with a pair", fixed: fixed(0, 3, 0), first: cpe << 4},
		{name: "unknown layout starting with a tagged channel", fixed: fixed(0, 3, 0), first: sce<<4 | 1},
		{name: "unknown layout starting with a program config", fixed: fixed(0, 3, 0), first: 5 << 4},
		{
			name: "3.0", fixed: fixed(0, 3, 3), first: sce << 4,
			wantOK: true, wantSize: 19, want: []element{{sce, 0}, {cpe, 0}},
		},
		{
			name: "4.0", fixed: fixed(0, 3, 4), first: sce << 4,
			wantOK: true, wantSize: 22, want: []element{{sce, 0}, {cpe, 0}, {sce, 1}},
		},
		{
			name: "5.0", fixed: fixed(0, 3, 5), first: sce << 4,
			wantOK: true, wantSize: 24, want: []element{{sce, 0}, {cpe, 0}, {cpe, 1}},
		},
		{
			name: "5.1", fixed: fixed(0, 3, 6), fullness: 0x155, first: sce << 4,
			wantOK: true, wantSize: 28, want: []element{{sce, 0}, {cpe, 0}, {cpe, 1}, {lfe, 0}},
		},
		{
			name: "5.1 without CRC at 32 kHz", fixed: fixed(1, 5, 6), first: sce << 4,
			wantOK: true, wantSize: 26, want: []element{{sce, 0}, {cpe, 0}, {cpe, 1}, {lfe, 0}},
		},
		{
			name: "7.1", fixed: fixed(0, 3, 7), first: sce << 4,
			wantOK: true, wantSize: 33, want: []element{{sce, 0}, {cpe, 0}, {cpe, 1}, {cpe, 2}, {lfe, 0}},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			frame, ok := audio.SilentFrame(tc.fixed, tc.fullness, tc.first)
			assert.Equal(t, tc.wantOK, ok)
			if !tc.wantOK {
				assert.Nil(t, frame)
				return
			}
			if tc.wantBytes != nil {
				assert.Equal(t, tc.wantBytes, frame)
			}
			if !assert.Len(t, frame, tc.wantSize) {
				return
			}
			header, ok := audio.ParseADTSHeader(frame)
			if !assert.True(t, ok) {
				return
			}
			assert.Equal(t, tc.fixed, header.Fixed)
			assert.Equal(t, tc.fullness, header.Fullness)
			assert.Equal(t, len(frame), header.Length)

			// Walk the raw data block with an independent reader and collect
			// the bits the CRC has to cover.
			r := bitReader{data: frame, pos: header.HeaderSize * 8}
			protected := frame[:7:7]
			crc := audio.CRC16(0xFFFF, protected, 0, 56)
			cover := func(from int, to int, size int) {
				crc = audio.CRC16(crc, frame, from, to-from)
				crc = audio.CRC16(crc, nil, 0, size-(to-from))
			}
			// stream reads an individual_channel_stream without ics_info.
			stream := func() {
				r.read(8)                               // global_gain
				assert.Zero(t, r.read(3), "tool flags") // pulse, TNS, gain control
			}
			// info reads ics_info and checks that no band is coded.
			info := func() {
				assert.Zero(t, r.read(1), "ics_reserved_bit")
				assert.Zero(t, r.read(2), "window_sequence")
				r.read(1) // window_shape
				assert.Zero(t, r.read(6), "max_sfb")
				assert.Zero(t, r.read(1), "predictor_data_present")
			}
			var got []element
			for {
				id := r.read(3)
				if id == 7 {
					break
				}
				start := r.pos
				got = append(got, element{id: id, tag: r.read(4)})
				switch id {
				case sce, lfe:
					r.read(8) // global_gain
					info()
					assert.Zero(t, r.read(3), "tool flags")
					cover(start, r.pos, 192)
				case cpe:
					assert.Equal(t, 1, r.read(1), "common_window")
					info()
					assert.Zero(t, r.read(2), "ms_mask_present")
					stream()
					second := r.pos
					stream()
					cover(start, r.pos, 192)
					cover(second, r.pos, 128)
				default:
					assert.Fail(t, "unexpected element", "id %d", id)
					return
				}
			}
			assert.Equal(t, tc.want, got)
			// Only padding up to the byte boundary may follow.
			assert.Equal(t, len(frame), (r.pos+7)/8)
			for r.pos < len(frame)*8 {
				assert.Zero(t, r.read(1), "padding")
			}
			if !header.ProtectionAbsent {
				assert.Equal(t, crc, uint16(frame[7])<<8|uint16(frame[8]))
			}
		})
	}
}

// bitReader reads bit fields, most significant bit first.
type bitReader struct {
	data []byte
	pos  int
}

// read returns the next n bits.
func (r *bitReader) read(n int) (v int) {
	for range n {
		v = v<<1 | int(r.data[r.pos>>3]>>(7-r.pos&7))&1
		r.pos++
	}
	return
}

func TestCRCExplained(t *testing.T) {
	t.Parallel()

	// short returns the silent frame of the given configuration, whose
	// elements are shorter than what the CRC covers.
	short := func(fixed uint32, first uint8) (frame []byte) {
		frame, _ = audio.SilentFrame(fixed, testFullness, first)
		return
	}
	// mono returns a frame with a single channel element and its CRC.
	mono := func() (frame []byte) {
		frame = testFrame(testFixed(0, 3, 1), 0x06, 1, 300)
		testSign(frame, 0)
		return
	}
	// flipped returns frame with one bit of the given byte flipped.
	flipped := func(frame []byte, index int) (out []byte) {
		out = append([]byte{}, frame...)
		out[index] ^= 0x10
		return
	}

	testcases := []struct {
		name          string
		frame         []byte
		wantExplained bool
		wantKnown     bool
	}{
		{name: "pair, second stream right behind the first bits", frame: testProtected(1, 400, 30), wantExplained: true, wantKnown: true},
		{name: "pair, second stream in the middle", frame: testProtected(2, 400, 1501), wantExplained: true, wantKnown: true},
		{name: "pair, second stream ends with the frame", frame: testProtected(3, 400, (400-9)*8-128), wantExplained: true, wantKnown: true},
		{name: "pair, short frame", frame: testProtected(4, 60, 77), wantExplained: true, wantKnown: true},
		{name: "pair, silent frame", frame: short(testStereo, 0x12), wantExplained: true, wantKnown: true},
		{name: "pair, header altered", frame: flipped(testProtected(1, 400, 30), 6), wantKnown: true},
		{name: "pair, element altered", frame: flipped(testProtected(2, 400, 1501), 21), wantKnown: true},
		{name: "pair, CRC altered", frame: flipped(testProtected(2, 400, 1501), 8), wantKnown: true},
		{name: "pair, silent frame altered", frame: flipped(short(testStereo, 0x12), 11), wantKnown: true},
		// Bits that the CRC does not cover.
		{name: "pair, altered behind the protected bits", frame: flipped(testProtected(1, 400, 30), 300), wantExplained: true, wantKnown: true},
		{name: "mono", frame: mono(), wantExplained: true, wantKnown: true},
		{name: "mono, silent frame", frame: short(testFixed(0, 3, 1), 0x03), wantExplained: true, wantKnown: true},
		{name: "mono, element altered", frame: flipped(mono(), 20), wantKnown: true},
		{name: "mono, altered behind the protected bits", frame: flipped(mono(), 100), wantExplained: true, wantKnown: true},
		{name: "without CRC", frame: testFrame(testFixed(1, 3, 2), testPair, 1, 300)},
		{name: "5.1", frame: testFrame(testFixed(0, 3, 6), 0x00, 1, 300)},
		{name: "dual mono", frame: testFrame(testFixed(0, 3, 0), 0x00, 1, 300)},
		{name: "stereo that does not start with a pair", frame: testFrame(testStereo, 0x00, 1, 300)},
		{name: "no frame", frame: []byte{1, 2, 3}},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			explained, known := audio.CRCExplained(tc.frame)
			assert.Equal(t, tc.wantExplained, explained)
			assert.Equal(t, tc.wantKnown, known)
		})
	}
}
