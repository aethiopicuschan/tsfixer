package audio_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/audio"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

func TestAuto(t *testing.T) {
	t.Parallel()

	fixer := audio.NewAuto()
	assert.Equal(t, types.TypeAudio, fixer.Type())
	assert.Equal(t, "auto", fixer.Name())
}

func TestAuto_Choice(t *testing.T) {
	t.Parallel()

	const longStart = 1
	fade, repeat, silence := audio.NewFade(), audio.NewRepeat(), audio.NewSilence()
	// special returns frames of which the given ones are not fit for a fade.
	special := func(numbers ...int) (frames playable) {
		frames = playable{fixed: testStereo, window: func(i int) (window int) {
			for _, n := range numbers {
				if i == n {
					window = longStart
				}
			}
			return
		}}
		return
	}
	testcases := []struct {
		name   string
		frames playable
		// lost lists the PES packets that are lost.
		lost []int
		want types.Fixer
	}{
		{name: "one frame", frames: special(), lost: []int{30}, want: fade},
		{name: "several frames", frames: special(), lost: []int{30, 31, 32}, want: fade},
		{name: "one frame, the one in front is not fit", frames: special(29), lost: []int{30}, want: fade},
		{name: "one frame, the one behind is not fit", frames: special(31), lost: []int{30}, want: fade},
		{name: "one frame, none is fit", frames: special(29, 31), lost: []int{30}, want: repeat},
		{name: "several frames, none is fit", frames: special(29, 32), lost: []int{30, 31}, want: silence},
		{name: "one frame with SBR data", frames: playable{fixed: testStereo, extension: 0xD}, lost: []int{30}, want: repeat},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := layout{frames: 60, frame: func(i int) []byte { return tc.frames.frame(t, i, 0) }}.build()
			input := tstest.Drop(s.data, s.packetsOf(tc.lost...)...)
			out := fix(t, audio.NewAuto(), input)
			assert.True(t, bytes.Equal(fix(t, tc.want, input), out), "output differs from the one of the %s fixer", tc.want.Name())
			if tc.want != types.Fixer(silence) {
				assert.False(t, bytes.Equal(fix(t, silence, input), out), "the gap is silent")
			}
		})
	}
}

// The method is chosen for every hole on its own.
func TestAuto_Mixed(t *testing.T) {
	t.Parallel()

	frames := playable{fixed: testStereo, window: func(i int) (window int) {
		if i == 19 || i == 21 {
			window = 1
		}
		return
	}}
	s := layout{frames: 60, frame: func(i int) []byte { return frames.frame(t, i, 0) }}.build()
	indices := s.packetsOf(20, 40, 41)
	lost := s.lost(indices...)
	out := fix(t, audio.NewAuto(), tstest.Drop(s.data, indices...))

	expected := s.concealed(t, lost, false)
	frames.faded(t, expected, lost, 0, func(i int) bool { return i != 19 && i != 21 })
	expected[20].data = s.frames[19]
	assertFrames(t, expected, out, testAudioPID, 0, false)
}
