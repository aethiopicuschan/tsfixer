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

const (
	// testFadeFrames and testFadeStep are the length of a fade in frames and
	// the number of steps global_gain changes by per frame.
	testFadeFrames = 16
	testFadeStep   = 2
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
	info := func() { write(1<<1, 11) } // one long window with max_sfb = 1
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

// reductions returns the number of steps every frame is to be lowered by,
// given which frames are silent.
func reductions(silent []bool) (steps []int) {
	steps = make([]int, len(silent))
	for i := range silent {
		for j := range silent {
			if distance := max(i-j, j-i); silent[j] && distance > 0 {
				steps[i] = max(steps[i], testFadeStep*(testFadeFrames+1-distance))
			}
		}
	}
	return
}

func TestFade(t *testing.T) {
	t.Parallel()

	fixer := audio.NewFade()
	assert.Equal(t, types.TypeAudio, fixer.Type())
	assert.Equal(t, "fade", fixer.Name())
}

func TestFade_Volume(t *testing.T) {
	t.Parallel()

	stereo := playable{fixed: testStereo}
	testcases := []struct {
		name   string
		frames playable
		layout layout
		// lost lists the PES packets that are lost.
		lost []int
		// untouched tells that no volume may change.
		untouched bool
	}{
		{name: "undamaged", frames: stereo, layout: layout{frames: 60}},
		{name: "single frame", frames: stereo, layout: layout{frames: 60}, lost: []int{30}},
		{name: "several frames", frames: stereo, layout: layout{frames: 60}, lost: []int{30, 31, 32}},
		{name: "fades meet", frames: stereo, layout: layout{frames: 80}, lost: []int{30, 41}},
		{name: "two frames between losses", frames: stereo, layout: layout{frames: 60}, lost: []int{30, 33}},
		{name: "fades touch", frames: stereo, layout: layout{frames: 100}, lost: []int{30, 63}},
		{name: "near the start", frames: stereo, layout: layout{frames: 60}, lost: []int{3}},
		{name: "near the end", frames: stereo, layout: layout{frames: 60}, lost: []int{55}},
		{name: "two frames per PES packet", frames: stereo, layout: layout{frames: 80, perPES: 2}, lost: []int{20}},
		{name: "frames straddle PES packets", frames: stereo, layout: layout{frames: 80, pesSize: 720}, lost: []int{12}},
		{name: "frames straddle small PES packets", frames: stereo, layout: layout{frames: 80, pesSize: 150}, lost: []int{60}},
		{name: "second audio stream", frames: stereo, layout: layout{frames: 60, second: true}, lost: []int{30}},
		{name: "mono without CRC", frames: playable{fixed: testFixed(1, 3, 1), elements: []int{0}}, layout: layout{frames: 60}, lost: []int{30}},
		{name: "dual mono", frames: playable{fixed: testFixed(0, 3, 0), elements: []int{0, 0}, gains: []int{150, 120}}, layout: layout{frames: 60}, lost: []int{30}},
		{name: "5.1 channels", frames: playable{fixed: testFixed(0, 3, 6), elements: []int{0, 1, 1, 3}, gains: []int{150, 140, 141, 130, 131, 120}}, layout: layout{frames: 60}, lost: []int{30}},
		{name: "silent channel does not hold back the other", frames: playable{fixed: testStereo, gains: []int{150, 0}}, layout: layout{frames: 60}, lost: []int{30}},
		{name: "gain reaches its limit", frames: playable{fixed: testStereo, gains: []int{150, 10}}, layout: layout{frames: 60}, lost: []int{30}},
		{name: "SBR data", frames: playable{fixed: testStereo, extension: 0xD}, layout: layout{frames: 60}, lost: []int{30}, untouched: true},
		{name: "SBR data with CRC", frames: playable{fixed: testStereo, extension: 0xE}, layout: layout{frames: 60}, lost: []int{30}, untouched: true},
		{name: "CRC is not understood", frames: playable{fixed: testStereo, badCRC: true}, layout: layout{frames: 60}, lost: []int{30}, untouched: true},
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
			for i, steps := range reductions(lost) {
				if !lost[i] && !tc.untouched {
					expected[i].data = tc.frames.frame(t, i, steps)
				}
			}
			assertFrames(t, expected, out, testAudioPID, 0, false)
			assert.Zero(t, lossesOf(out, testAudioPID))
		})
	}
}

func TestFade_LongHole(t *testing.T) {
	t.Parallel()

	frames := playable{fixed: testStereo}
	frame := func(i int) []byte { return frames.frame(t, i, 0) }
	testcases := []struct {
		name   string
		layout layout
	}{
		{name: "aligned", layout: layout{frames: 700, frame: frame}},
		{name: "frames straddle PES packets", layout: layout{frames: 700, frame: frame, pesSize: 720}},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// A hole that is too long to be filled stays a hole, but the sound
			// fades out in front of it and in behind it.
			s := tc.layout.build()
			var pes []int
			for i := len(s.pes) / 10; i < len(s.pes)*9/10; i++ {
				pes = append(pes, i)
			}
			indices := s.packetsOf(pes...)
			lost := s.lost(indices...)
			out := fix(t, audio.NewFade(), tstest.Drop(s.data, indices...))

			var expected []want
			for i, steps := range reductions(lost) {
				if !lost[i] {
					expected = append(expected, want{data: frames.frame(t, i, steps), pts: s.pts[i]})
				}
			}
			assertFrames(t, expected, out, testAudioPID, 0, true)
			assert.Equal(t, 1, lossesOf(out, testAudioPID))
		})
	}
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

				// Apart from the volume the output is that of Silence, and
				// the volume follows from where the silence is.
				input := randomDamage(s, rand.New(rand.NewPCG(seed, 2)))
				skip := max(s.offsets[first], 0)
				expected := framesOf(t, fix(t, audio.NewSilence(), input), testAudioPID, skip, false)
				out := fix(t, audio.NewFade(), input)
				got := framesOf(t, out, testAudioPID, skip, false)
				if !assert.Len(t, got, len(expected)) {
					return
				}
				holes := make([]bool, len(expected))
				for i := range expected {
					holes[i] = bytes.Equal(expected[i].data, silent)
				}
				assert.Contains(t, holes, true)
				for i, steps := range reductions(holes) {
					if !holes[i] {
						expected[i].data = frames.frame(t, first+i, steps)
					}
				}
				assert.Equal(t, expected, got)
				assert.Zero(t, lossesOf(out, testAudioPID))
				assert.Zero(t, len(out)%ts.PacketSize)
			})
		}
	}
}
