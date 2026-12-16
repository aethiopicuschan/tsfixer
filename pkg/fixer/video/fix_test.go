package video_test

import (
	"io"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	fixers "github.com/aethiopicuschan/tsfixer/pkg/fixer"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

// allFixers returns the fixers that share the handler of the package.
func allFixers() (fixers []types.Fixer) {
	fixers = []types.Fixer{video.NewTrim(), video.NewSlice(), video.NewMV(), video.NewAuto(), video.NewFreeze()}
	return
}

func TestFix_Idempotent(t *testing.T) {
	t.Parallel()

	for _, tc := range slices.Concat(scenarios, freezeScenarios) {
		for _, fixer := range allFixers() {
			t.Run(tc.name+"/"+fixer.Name(), func(t *testing.T) {
				t.Parallel()

				once := fix(t, fixer, tc.damage(tc.stream()))
				twice := fix(t, fixer, once)
				assert.True(t, string(once) == string(twice), "the second pass changed the stream")
			})
		}
	}
}

func TestFix_DuplicatePacket(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name string
		// damage returns the stream with a packet of picture 9 sent twice.
		damage func(s *testStream) (data []byte)
		// wantKept reports that the stream has to pass through unchanged.
		wantKept bool
	}{
		{
			name: "behind a loss on another PID",
			damage: func(s *testStream) (data []byte) {
				data = tstest.Duplicate(s.data, s.first[9]+7)
				data = tstest.Drop(data, s.audio[8])
				return
			},
		},
		{
			name: "behind a damaged picture",
			damage: func(s *testStream) (data []byte) {
				data = tstest.Duplicate(s.data, s.first[9]+7)
				data = tstest.Drop(data, s.rowPackets(8, 4, 6)...)
				return
			},
		},
		{
			name: "far from any loss",
			damage: func(s *testStream) (data []byte) {
				data = tstest.Duplicate(s.data, s.first[9]+7)
				return
			},
			wantKept: true,
		},
	}

	for _, tc := range testcases {
		for _, fixer := range allFixers() {
			t.Run(tc.name+"/"+fixer.Name(), func(t *testing.T) {
				t.Parallel()

				s := buildStream(gops(3), 2)
				damaged := tc.damage(s)
				out := fix(t, fixer, damaged)
				if tc.wantKept {
					assert.True(t, string(damaged) == string(out), "output differs from input")
					return
				}
				// The picture is the original one and no packet of the
				// video shows up twice: every packet has its own counter.
				units := videoUnits(t, out)
				if assert.Len(t, units, len(s.pictures)) {
					assert.Equal(t, s.pictures[9], units[9].Payload)
					assert.Equal(t, ts.PacketCount(ts.PES{RawHeader: units[9].RawHeader, Payload: units[9].Payload}), units[9].Packets())
				}
				var last byte = 0xFF
				for _, index := range tstest.PacketsOf(out, testVideoPID) {
					counter := out[index*ts.PacketSize+3] & 0x0F
					assert.NotEqual(t, last, counter, "packet %d", index)
					last = counter
				}
			})
		}
	}
}

func TestFix_SequenceChange(t *testing.T) {
	t.Parallel()

	// The second group of pictures begins a sequence of half the height.
	const smallRows = testMBHeight / 2
	specs := gops(3)
	for i := 6; i < len(specs); i++ {
		specs[i].height = testHeight / 2
		specs[i].rows = smallRows
	}

	for _, fixer := range allFixers() {
		t.Run(fixer.Name(), func(t *testing.T) {
			t.Parallel()

			s := buildStream(specs, 2)
			// Without damage the change is nothing to care about.
			assert.True(t, string(s.data) == string(fix(t, fixer, s.data)), "output differs from input")

			// The I picture that brings the new sequence header loses rows.
			damaged := s.dropRows(6, 3, 5)
			out := fix(t, fixer, damaged)
			checkStream(t, damaged, out, 0)
			units := videoUnits(t, out)
			if !assert.Len(t, units, len(s.pictures)) {
				return
			}
			for i, u := range units {
				if i == 6 {
					// Trimmed: the headers of the new sequence stay and
					// no row is made up for it.
					checkTrimmed(t, s.pictures[i], u.Payload, []int{1, 2, 6, 7, 8})
					continue
				}
				// No picture of the old format follows the new header.
				assert.Equal(t, s.pictures[i], u.Payload, "picture %d", i)
			}
		})
	}
}

func TestFix_FillLimit(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name string
		// missing is the number of pictures that are lost.
		missing int
		// wantFilled reports that the hole has to be filled.
		wantFilled bool
	}{
		{
			name:       "longest hole that is filled",
			missing:    unfilledPictures - 1,
			wantFilled: true,
		},
		{
			name:    "shortest hole that is left open",
			missing: unfilledPictures,
		},
	}

	for _, tc := range testcases {
		for _, fixer := range []types.Fixer{video.NewSlice(), video.NewMV(), video.NewAuto(), video.NewFreeze()} {
			t.Run(tc.name+"/"+fixer.Name(), func(t *testing.T) {
				t.Parallel()

				s := buildStream(shiftFrom(9, tc.missing), 2)
				damaged := tstest.Drop(s.data, s.rowPackets(8, 15, 16)...)
				out := fix(t, fixer, damaged)
				units := videoUnits(t, out)
				holes := 0
				for i := 1; i < len(units); i++ {
					if units[i].Header.DecodeTime().Sub(units[i-1].Header.DecodeTime()) != testFramePeriod {
						holes++
					}
				}
				if tc.wantFilled {
					assert.Len(t, units, len(s.pictures)+tc.missing)
					assert.Zero(t, holes)
					assert.Zero(t, continuityErrorsOn(out, testVideoPID))
					return
				}
				assert.Len(t, units, len(s.pictures))
				assert.Equal(t, 1, holes)
				// The loss that is not filled stays visible.
				assert.Equal(t, 1, continuityErrorsOn(out, testVideoPID))
			})
		}
	}
}

func TestFix_Select(t *testing.T) {
	t.Parallel()

	for _, fixer := range allFixers() {
		t.Run(fixer.Name(), func(t *testing.T) {
			t.Parallel()

			stream, ok := fixer.(types.StreamFixer)
			if !assert.True(t, ok) {
				return
			}
			assert.Nil(t, stream.Select(ts.Program{}, ts.Stream{PID: testAudioPID, Type: ts.StreamTypeAACADTS}))
			first := stream.Select(ts.Program{}, ts.Stream{PID: testVideoPID, Type: ts.StreamTypeMPEG2Video})
			second := stream.Select(ts.Program{}, ts.Stream{PID: testVideoPID, Type: ts.StreamTypeMPEG2Video})
			assert.NotNil(t, first)
			assert.NotSame(t, first, second)

			// A transformer built on Select does what Fix does.
			s := buildStream(gops(3), 2)
			damaged := s.dropRows(9, 6, 9)
			out, err := readAll(ts.NewTransformer(bytesReader(damaged), ts.Config{Select: stream.Select}))
			assert.NoError(t, err)
			assert.True(t, string(fix(t, fixer, damaged)) == string(out), "output differs from the one of Fix")
		})
	}
}

// rewriter is a stand-in for an audio fixer: it writes every PES packet of
// the audio stream anew, which repairs the continuity counters of its PID
// like any fixer does.
type rewriter struct{}

// Type implements types.Fixer.
func (rewriter) Type() (t types.Type) {
	t = types.TypeAudio
	return
}

// Name implements types.Fixer.
func (rewriter) Name() (name string) {
	name = "rewriter"
	return
}

// Description implements types.Fixer.
func (rewriter) Description() (description string) {
	description = "rewriter for tests"
	return
}

// Fix implements types.Fixer.
func (r rewriter) Fix(input io.Reader) (output io.Reader, err error) {
	output = ts.NewTransformer(input, ts.Config{Select: r.Select})
	return
}

// Select implements types.StreamFixer.
func (rewriter) Select(program ts.Program, stream ts.Stream) (handler ts.Handler) {
	if stream.Type != ts.StreamTypeAACADTS {
		return
	}
	handler = ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) (err error) {
		if u.HeaderLost {
			err = e.Replace(u)
			return
		}
		err = e.Replace(u, ts.PES{RawHeader: u.RawHeader, Payload: u.Payload})
		return
	})
	return
}

func TestFix_SinglePass(t *testing.T) {
	t.Parallel()

	for _, fixer := range []types.Fixer{video.NewSlice(), video.NewMV(), video.NewAuto(), video.NewFreeze()} {
		t.Run(fixer.Name(), func(t *testing.T) {
			t.Parallel()

			// A picture is missing without a gap on the video PID. Only the
			// loss on the audio PID at that time tells that it was lost.
			s := buildStream(shiftFrom(9, 1), 2)
			damaged := tstest.Drop(s.data, s.audio[8])
			alone := videoUnits(t, fix(t, fixer, damaged))
			assert.Len(t, alone, len(s.pictures)+1)

			// Behind a fixer that repaired the audio PID that hint is gone.
			first, err := rewriter{}.Fix(bytesReader(damaged))
			assert.NoError(t, err)
			second, err := fixer.Fix(first)
			assert.NoError(t, err)
			chained, err := readAll(second)
			assert.NoError(t, err)
			assert.Len(t, videoUnits(t, chained), len(s.pictures))

			// In one pass both see the stream as it was recorded.
			for _, order := range [][]types.Fixer{{fixer, rewriter{}}, {rewriter{}, fixer}} {
				output, err := fixers.Fix(bytesReader(damaged), order...)
				assert.NoError(t, err)
				out, err := readAll(output)
				assert.NoError(t, err)
				units := videoUnits(t, out)
				if !assert.Len(t, units, len(alone)) {
					continue
				}
				for i, u := range units {
					assert.Equal(t, alone[i].Payload, u.Payload, "picture %d", i)
					assert.Equal(t, alone[i].Header.DecodeTime(), u.Header.DecodeTime(), "picture %d", i)
				}
				assert.Empty(t, tstest.ContinuityErrors(out))
			}
		})
	}
}

func TestFix_LostStuffing(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name string
		// row is the row of picture 9 whose second packet is lost, which
		// holds nothing but zero stuffing.
		row int
	}{
		{
			name: "behind a slice in the middle of the picture",
			row:  7,
		},
		{
			name: "behind the last slice of the picture",
			row:  testMBHeight,
		},
	}

	for _, tc := range testcases {
		for _, fixer := range allFixers() {
			t.Run(tc.name+"/"+fixer.Name(), func(t *testing.T) {
				t.Parallel()

				s := buildStream(gops(3), 2)
				damaged := tstest.Drop(s.data, s.rowPackets(9, tc.row, tc.row)[1])
				assert.Equal(t, 1, continuityErrorsOn(damaged, testVideoPID))
				out := fix(t, fixer, damaged)
				// Nothing of the picture is missing: it stays, and its
				// packets are continuous again.
				checkStream(t, damaged, out, 0)
				units := videoUnits(t, out)
				if !assert.Len(t, units, len(s.pictures)) {
					return
				}
				for i, u := range units {
					if i == 9 {
						checkTrimmed(t, s.pictures[i], u.Payload, allRows())
						continue
					}
					assert.Equal(t, s.pictures[i], u.Payload, "picture %d", i)
				}
			})
		}
	}
}
