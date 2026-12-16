package audio_test

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/audio"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

// randomDamage applies a few random bursts to the middle of s: runs of
// packets of all PIDs are lost, written twice or both, as recorders do.
func randomDamage(s stream, r *rand.Rand) (data []byte) {
	packets := tstest.Split(s.data)
	// The first and the last PES packets stay intact, so that the stream
	// starts and ends with frames whose place on the timeline is known.
	from, to := s.pes[8][0], s.pes[len(s.pes)-8][0]
	type burst struct {
		at, lost, back int
	}
	// The bursts lie far enough apart to stay separate events: two losses
	// in one PES packet can leave bytes that nothing places on the timeline.
	const spacing = 120
	var bursts []burst
	for at := from + r.IntN(spacing); at < to-spacing && len(bursts) < 4; at += spacing + r.IntN((to-from)/2) {
		b := burst{at: at, lost: r.IntN(40)}
		if r.IntN(3) == 0 {
			b.back = 1 + r.IntN(12)
		}
		bursts = append(bursts, b)
	}
	skip := 0
	for i, packet := range packets {
		for _, b := range bursts {
			if b.at != i {
				continue
			}
			skip = max(skip, b.lost)
			// A stretch in front of the burst is written again.
			for j := max(i-b.back, from); j < i; j++ {
				data = append(data, packets[j]...)
			}
		}
		if skip > 0 && i < to {
			skip--
			// The clock survives every burst, as the tables do in a
			// recording: a real stream has more PIDs than this one.
			if ts.ParsePacket(packet).PID != testPCRPID {
				continue
			}
		}
		data = append(data, packet...)
	}
	return
}

func TestConceal_Random(t *testing.T) {
	t.Parallel()

	layouts := []struct {
		name   string
		layout layout
	}{
		{name: "aligned", layout: layout{frames: 120}},
		{name: "straddling", layout: layout{frames: 120, pesSize: 720, lead: 100}},
		{name: "small frames", layout: layout{frames: 300, pesSize: 720, lead: 20, frame: func(i int) []byte {
			return testFrame(testStereo, testPair, i, 60+i%5*4)
		}}},
		{name: "second audio stream", layout: layout{frames: 120, second: true}},
	}

	for _, l := range layouts {
		s := l.layout.build()
		skip := 0
		if l.layout.lead > 0 {
			skip = s.offsets[1]
		}
		for seed := range uint64(30) {
			for _, fixer := range []types.Fixer{audio.NewSilence(), audio.NewRepeat(), audio.NewFade(), audio.NewAuto()} {
				t.Run(fmt.Sprintf("%s/%d/%s", l.name, seed, fixer.Name()), func(t *testing.T) {
					t.Parallel()

					input := randomDamage(s, rand.New(rand.NewPCG(seed, 1)))
					out := fix(t, fixer, input)

					assert.Zero(t, len(out)%ts.PacketSize)
					assert.True(t, bytes.Equal(tstest.WithoutPID(input, testAudioPID, testSecondPID), tstest.WithoutPID(out, testAudioPID, testSecondPID)), "other PIDs changed")
					// Whatever was lost, the stream comes out as an unbroken
					// chain of frames, one for every slot of the timeline.
					frames := framesOf(t, out, testAudioPID, skip, false)
					first := len(s.frames) - len(s.concealed(t, make([]bool, len(s.frames)), false))
					if !assert.Len(t, frames, len(s.frames)-first) {
						return
					}
					silent := testSilent(t, s.frames[0])
					for i, frame := range frames {
						if frame.pts.Valid() {
							assert.Equal(t, s.pts[first+i], frame.pts, "PTS of frame %d", i)
						}
						// Every frame is the original, silence or, for a
						// single lost frame, the frame in front of it.
						switch {
						case bytes.Equal(frame.data, s.frames[first+i]):
						case bytes.Equal(frame.data, silent):
						case repeats(fixer) && i > 0 && bytes.Equal(frame.data, s.frames[first+i-1]):
						default:
							assert.Fail(t, "unexpected frame", "frame %d", i)
						}
					}
					assert.Zero(t, lossesOf(out, testAudioPID))
				})
			}
		}
	}
}
