package video_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
)

func TestAuto(t *testing.T) {
	t.Parallel()

	fixer := video.NewAuto()
	assert.Equal(t, types.TypeVideo, fixer.Type())
	assert.Equal(t, "auto", fixer.Name())
}

// movingStream returns a stream whose picture at index moves sideways by the
// given number of half samples, or is intra coded if motion is negative.
func movingStream(index int, motion int) (s *testStream) {
	specs := gops(3)
	spec := &specs[index]
	extension := testExtension(spec.codingType, video.StructureFrame)
	spec.slice = func(row int, quantiser uint8) (es []byte) {
		if motion >= 0 {
			predictions := make([]video.Prediction, testMBWidth)
			for column := range predictions {
				predictions[column] = forward(int16(motion), 0)
			}
			es = video.AppendPredictedSlice(nil, video.PredictedSlice{
				Row: row, CodingType: spec.codingType, FCode: extension.FCode, QuantiserScaleCode: quantiser, Predictions: predictions,
			})
			return
		}
		bits := []video.BitField{bit(uint32(quantiser), 5), bit(0, 1)}
		for range testMBWidth {
			bits = append(bits, bit(1, 1), bit(3, 5), bit(0, 1))
			for range 4 {
				bits = append(bits, bit(4, 3), bit(2, 2))
			}
			for range 2 {
				bits = append(bits, bit(0, 2), bit(2, 2))
			}
		}
		es = video.WriteBits([]byte{0, 0, 1, byte(row)}, bits...)
		return
	}
	s = buildStream(specs, 2)
	return
}

func TestAuto_Choice(t *testing.T) {
	t.Parallel()

	freeze, slice, mv := video.NewFreeze(), video.NewSlice(), video.NewMV()
	testcases := []struct {
		name string
		// picture is the index of the damaged picture: 9 is a P picture and 8
		// a B picture whose motion counts one and a half times.
		picture int
		// motion is the motion in half samples, or negative for a picture that
		// is intra coded.
		motion int
		// first and last are the rows that are lost.
		first int
		last  int
		want  types.Fixer
	}{
		{name: "P picture, small gap, moderate motion", picture: 9, motion: 16, first: 6, last: 8, want: mv},
		{name: "P picture, half of the rows, moderate motion", picture: 9, motion: 16, first: 6, last: 13, want: mv},
		{name: "P picture, more than half of the rows, moderate motion", picture: 9, motion: 16, first: 6, last: 14, want: freeze},
		{name: "P picture, small gap, fast motion", picture: 9, motion: 40, first: 6, last: 8, want: mv},
		{name: "P picture, quarter of the rows, fast motion", picture: 9, motion: 40, first: 6, last: 9, want: freeze},
		{name: "P picture, small gap, intra coded", picture: 9, motion: -1, first: 6, last: 7, want: mv},
		{name: "P picture, larger gap, intra coded", picture: 9, motion: -1, first: 6, last: 8, want: freeze},
		{name: "P picture, no row left", picture: 9, motion: 0, first: 1, last: 16, want: freeze},
		{name: "B picture, wide gap, little motion", picture: 8, motion: 4, first: 6, last: 9, want: slice},
		{name: "B picture, small gap, little motion", picture: 8, motion: 4, first: 6, last: 8, want: mv},
		{name: "B picture, wide gap, moderate motion", picture: 8, motion: 8, first: 6, last: 13, want: mv},
		{name: "B picture, most of the rows, fast motion", picture: 8, motion: 40, first: 2, last: 15, want: mv},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			damaged := movingStream(tc.picture, tc.motion).dropRows(tc.picture, tc.first, tc.last)
			out := fix(t, video.NewAuto(), damaged)
			checkStream(t, damaged, out, 0)
			assert.True(t, string(fix(t, tc.want, damaged)) == string(out), "output differs from the one of the %s fixer", tc.want.Name())
			// Where moving makes a difference, the choice must show.
			if tc.picture == 8 && tc.motion > 0 {
				assert.False(t, string(fix(t, slice, damaged)) == string(fix(t, mv, damaged)), "both methods give the same")
			}
		})
	}
}

// In a still scene a P picture is repaired even if hardly anything is left of
// it, so nothing else has to be replaced.
func TestAuto_StillPicture(t *testing.T) {
	t.Parallel()

	const picture = 9
	s := movingStream(picture, 0)
	damaged := s.dropRows(picture, 2, 16)
	out := fix(t, video.NewAuto(), damaged)
	checkStream(t, damaged, out, 0)
	assert.False(t, string(fix(t, video.NewMV(), damaged)) == string(out), "the limit of the mv fixer applies")
	units := videoUnits(t, out)
	if !assert.Len(t, units, len(s.pictures)) {
		return
	}
	for i, u := range units {
		if i != picture {
			assert.Equal(t, s.pictures[i], u.Payload, "picture %d", i)
			continue
		}
		assert.Equal(t, allRows(), rowsOf(u.Payload))
		assert.Equal(t, sliceBytes(s.pictures[i], 1), sliceBytes(u.Payload, 1))
	}
}
