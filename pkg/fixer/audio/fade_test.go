package audio_test

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/aacsyntax"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/audio"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

// playable describes synthetic ADTS frames with a valid syntax.
type playable struct {
	fixed uint32
	// elements lists id_syn_ele of the channel elements; nil means a pair.
	elements []int
	// gains holds global_gain of every channel; a channel with a gain of 0
	// has no spectral data. nil means 150 for every channel.
	gains []int
	// extension is extension_type of the fill element.
	extension int
	// badCRC writes a wrong CRC.
	badCRC bool
	// window returns window_sequence of the i-th frame, which must not be 2
	// (short windows); nil means a plain long window.
	window func(i int) int
}

// frame returns the i-th frame with the gain of every channel lowered.
func (p playable) frame(t *testing.T, i int, reduction int) (frame []byte) {
	t.Helper()
	var bits []byte
	write := func(v int, n int) {
		for n--; n >= 0; n-- {
			bits = append(bits, byte(v>>n)&1)
		}
	}
	window := 0
	if p.window != nil {
		window = p.window(i)
	}
	info := func() { write(window<<8|1<<1, 11) } // one window with max_sfb = 1
	channel := 0
	stream := func(common bool) {
		gain := 150
		if p.gains != nil {
			gain = p.gains[channel]
		}
		channel++
		write(max(gain-reduction, 0), 8)
		if !common {
			info()
		}
		if gain == 0 {
			write(0<<5|1, 9) // the only band has no data
			write(0, 3)      // no pulse data, TNS or gain control
			return
		}
		write(1<<5|1, 9) // the only band uses codebook 1
		write(0, 1)      // its scale factor is global_gain
		write(0, 3)
		write(0, 1) // four zeros
	}
	elements, tags := p.elements, map[int]int{}
	if elements == nil {
		elements = []int{1}
	}
	for _, id := range elements {
		write(id, 3)
		write(tags[id], 4)
		tags[id]++
		if id != 1 {
			stream(false)
			continue
		}
		write(1, 1) // common_window
		info()
		write(0, 2) // ms_mask_present
		stream(true)
		stream(true)
	}
	// A fill element brings the frame to its size and tells it from others.
	size := 120 + i*53%150
	write(6, 3)
	write(15, 4)
	write(size+1-15, 8)
	write(p.extension, 4)
	for n := range size*8 - 4 {
		write((i*37+n/8*11)>>(n%7)&1&^(n%3), 1)
	}
	write(7, 3)

	header := 9
	if p.fixed>>12&1 == 1 {
		header = 7
	}
	frame = testFrame(p.fixed, 0, 0, header+(len(bits)+7)/8)
	clear(frame[header:])
	for n, bit := range bits {
		frame[header+n/8] |= bit << (7 - n%8)
	}
	if header == 7 {
		return
	}
	var syntax aacsyntax.Frame
	assert.NoError(t, syntax.ParseADTS(frame))
	crc := uint16(0xFFFF)
	for _, r := range syntax.CRCRanges {
		crc = audio.CRC16(audio.CRC16(crc, frame, r.Start, r.Bits), nil, 0, r.PaddedBits-r.Bits)
	}
	if p.badCRC {
		crc ^= 0x1234
	}
	frame[7], frame[8] = byte(crc>>8), byte(crc)
	return
}

// faded returns the frames Fade has to produce in place of the lost ones:
// up to six copies of the nearest usable frame, the first one 2 steps quieter
// and every other 4 steps quieter than the one before, and silence beyond.
// first is the number of the first frame in expected, whose other frames are
// left as they are.
func (p playable) faded(t *testing.T, expected []want, lost []bool, first int, usable func(i int) bool) {
	t.Helper()
	for i := range expected {
		if !lost[i] {
			continue
		}
		before, after := i, i
		for before >= 0 && lost[before] {
			before--
		}
		for after < len(lost) && lost[after] {
			after++
		}
		source, distance := -1, 7
		if before >= 0 && usable(first+before) {
			source, distance = before, i-before
		}
		if after < len(lost) && usable(first+after) && (source < 0 || after-i < distance) {
			source, distance = after, after-i
		}
		if distance <= 6 {
			expected[i].data = p.frame(t, first+source, 4*distance-2)
		}
	}
}

func TestFade(t *testing.T) {
	t.Parallel()

	fixer := audio.NewFade()
	assert.Equal(t, types.TypeAudio, fixer.Type())
	assert.Equal(t, "fade", fixer.Name())
}

func TestFade_Fill(t *testing.T) {
	t.Parallel()

	const (
		longStart = 1
		longStop  = 3
	)
	always := func(i int) bool { return true }
	never := func(i int) bool { return false }
	// windowAt returns a playable.window function with one special frame.
	windowAt := func(at int, window int) func(i int) int {
		return func(i int) int {
			if i == at {
				return window
			}
			return 0
		}
	}
	stereo := playable{fixed: testStereo}
	testcases := []struct {
		name   string
		frames playable
		layout layout
		// lost lists the PES packets that are lost.
		lost []int
		// usable tells which frames may be copied.
		usable func(i int) bool
	}{
		{name: "undamaged", frames: stereo, layout: layout{frames: 60}, usable: always},
		{name: "one frame", frames: stereo, layout: layout{frames: 60}, lost: []int{30}, usable: always},
		{name: "two frames", frames: stereo, layout: layout{frames: 60}, lost: []int{30, 31}, usable: always},
		{name: "three frames", frames: stereo, layout: layout{frames: 60}, lost: []int{30, 31, 32}, usable: always},
		{name: "as many frames as can be copied", frames: stereo, layout: layout{frames: 60}, lost: []int{20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31}, usable: always},
		{name: "silence in the middle", frames: stereo, layout: layout{frames: 60}, lost: []int{20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33}, usable: always},
		{name: "two losses", frames: stereo, layout: layout{frames: 60}, lost: []int{30, 33}, usable: always},
		{name: "two frames per PES packet", frames: stereo, layout: layout{frames: 80, perPES: 2}, lost: []int{20}, usable: always},
		{name: "frames straddle PES packets", frames: stereo, layout: layout{frames: 80, pesSize: 720}, lost: []int{12}, usable: always},
		{name: "frames straddle small PES packets", frames: stereo, layout: layout{frames: 80, pesSize: 150}, lost: []int{60}, usable: always},
		{name: "second audio stream", frames: stereo, layout: layout{frames: 60, second: true}, lost: []int{30}, usable: always},
		{name: "mono without CRC", frames: playable{fixed: testFixed(1, 3, 1), elements: []int{0}}, layout: layout{frames: 60}, lost: []int{30, 31, 32}, usable: always},
		{name: "dual mono", frames: playable{fixed: testFixed(0, 3, 0), elements: []int{0, 0}, gains: []int{150, 120}}, layout: layout{frames: 60}, lost: []int{30, 31, 32}, usable: always},
		{name: "5.1 channels", frames: playable{fixed: testFixed(0, 3, 6), elements: []int{0, 1, 1, 3}, gains: []int{150, 140, 141, 130, 131, 120}}, layout: layout{frames: 60}, lost: []int{30, 31, 32}, usable: always},
		{name: "silent channel does not hold back the other", frames: playable{fixed: testStereo, gains: []int{150, 0}}, layout: layout{frames: 60}, lost: []int{30, 31, 32}, usable: always},
		{name: "gain reaches its limit", frames: playable{fixed: testStereo, gains: []int{150, 4}}, layout: layout{frames: 60}, lost: []int{30, 31, 32, 33}, usable: always},
		{name: "window of the frame in front does not fit", frames: playable{fixed: testStereo, window: windowAt(29, longStart)}, layout: layout{frames: 60}, lost: []int{30, 31, 32}, usable: func(i int) bool { return i != 29 }},
		{name: "window of the frame behind does not fit", frames: playable{fixed: testStereo, window: windowAt(38, longStop)}, layout: layout{frames: 60}, lost: []int{30, 31, 32, 33, 34, 35, 36, 37}, usable: func(i int) bool { return i != 38 }},
		{name: "no window fits", frames: playable{fixed: testStereo, window: func(i int) int { return longStart }}, layout: layout{frames: 60}, lost: []int{30, 31}, usable: never},
		{name: "SBR data", frames: playable{fixed: testStereo, extension: 0xD}, layout: layout{frames: 60}, lost: []int{30}, usable: never},
		{name: "SBR data with CRC", frames: playable{fixed: testStereo, extension: 0xE}, layout: layout{frames: 60}, lost: []int{30}, usable: never},
		{name: "CRC is not understood", frames: playable{fixed: testStereo, badCRC: true}, layout: layout{frames: 60}, lost: []int{30}, usable: never},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tc.layout.frame = func(i int) []byte { return tc.frames.frame(t, i, 0) }
			s := tc.layout.build()
			indices := s.packetsOf(tc.lost...)
			input := tstest.Drop(s.data, indices...)
			out := fix(t, audio.NewFade(), input)

			assert.True(t, bytes.Equal(tstest.WithoutPID(input, testAudioPID), tstest.WithoutPID(out, testAudioPID)), "other PIDs changed")
			if len(tc.lost) == 0 {
				assert.True(t, bytes.Equal(input, out), "output differs from input")
				return
			}
			lost := s.lost(indices...)
			expected := s.concealed(t, lost, false)
			tc.frames.faded(t, expected, lost, 0, tc.usable)
			assertFrames(t, expected, out, testAudioPID, 0, false)
			assert.Zero(t, lossesOf(out, testAudioPID))
		})
	}
}

func TestFade_ConfigurationChange(t *testing.T) {
	t.Parallel()

	// The stream changes from stereo to mono while frames are lost. Only the
	// frame behind the loss is copied, so that the change happens once.
	stereo, mono := playable{fixed: testStereo}, playable{fixed: testFixed(0, 3, 1), elements: []int{0}}
	s := layout{frames: 60, frame: func(i int) []byte {
		if i < 31 {
			return stereo.frame(t, i, 0)
		}
		return mono.frame(t, i, 0)
	}}.build()
	indices := s.packetsOf(30, 31, 32)
	lost := s.lost(indices...)
	out := fix(t, audio.NewFade(), tstest.Drop(s.data, indices...))

	expected := s.concealed(t, lost, false)
	mono.faded(t, expected, lost, 0, func(i int) bool { return i >= 31 })
	assertFrames(t, expected, out, testAudioPID, 0, false)
}

func TestFade_Random(t *testing.T) {
	t.Parallel()

	frames := playable{fixed: testStereo}
	frame := func(i int) []byte { return frames.frame(t, i, 0) }
	layouts := []struct {
		name   string
		layout layout
	}{
		{name: "aligned", layout: layout{frames: 200, frame: frame}},
		{name: "straddling", layout: layout{frames: 300, frame: frame, pesSize: 720, lead: 100}},
		{name: "small PES packets", layout: layout{frames: 200, frame: frame, pesSize: 150, lead: 100}},
	}

	for _, l := range layouts {
		s := l.layout.build()
		first := 0
		for s.offsets[first] < 0 {
			first++
		}
		silent := testSilent(t, s.frames[0])
		for seed := range uint64(30) {
			t.Run(fmt.Sprintf("%s/%d", l.name, seed), func(t *testing.T) {
				t.Parallel()

				// The output is that of Silence with copies in place of the
				// silent frames that are close to an intact one.
				input := randomDamage(s, rand.New(rand.NewPCG(seed, 2)))
				skip := max(s.offsets[first], 0)
				expected := framesOf(t, fix(t, audio.NewSilence(), input), testAudioPID, skip, false)
				out := fix(t, audio.NewFade(), input)
				got := framesOf(t, out, testAudioPID, skip, false)
				lost := make([]bool, len(expected))
				for i := range expected {
					lost[i] = bytes.Equal(expected[i].data, silent)
				}
				assert.Contains(t, lost, true)
				frames.faded(t, expected, lost, first, func(i int) bool { return true })
				if !assert.Len(t, got, len(expected)) {
					return
				}
				// The size of the generated frames decides how they are cut
				// into PES packets, and so which of them have a PTS.
				for i := range expected {
					assert.Equal(t, expected[i].data, got[i].data, "frame %d", i)
					if got[i].pts.Valid() {
						assert.Equal(t, s.pts[first+i], got[i].pts, "PTS of frame %d", i)
					}
				}
				assert.Zero(t, lossesOf(out, testAudioPID))
				assert.Zero(t, len(out)%ts.PacketSize)
			})
		}
	}
}
