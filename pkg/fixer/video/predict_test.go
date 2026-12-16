package video_test

import (
	"math/rand/v2"
	"testing"

	"github.com/aethiopicuschan/m2vsyntax"
	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
)

// predictionsOf parses a slice, start code included, and returns the
// predictions of its macroblocks. None of them may have coefficients.
func predictionsOf(t *testing.T, es []byte, codingType uint8, extension video.PictureCodingExtension, mbWidth int) (predictions []video.Prediction) {
	t.Helper()
	slice, err := video.CheckSlice(codingType, extension, mbWidth, es[4:])
	if !assert.NoError(t, err) {
		return
	}
	assert.Zero(t, slice.FirstColumn)
	assert.Equal(t, mbWidth-1, slice.LastColumn)
	for _, mb := range slice.Macroblocks {
		assert.False(t, mb.Intra)
		assert.False(t, mb.Coded)
		predictions = append(predictions, video.Prediction{
			Directions: [2]bool{mb.MotionForward, mb.MotionBackward},
			Field:      mb.Prediction == m2vsyntax.FieldPrediction,
			Vectors:    mb.Vectors,
			Selects:    mb.FieldSelect,
		})
	}
	return
}

func TestAppendPredictedSlice(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name       string
		codingType uint8
		// fCode is used for all vectors.
		fCode [2]uint8
		// frameOnly sets frame_pred_frame_dct.
		frameOnly bool
	}{
		{name: "P picture", codingType: video.PictureTypeP, fCode: [2]uint8{5, 3}},
		{name: "B picture", codingType: video.PictureTypeB, fCode: [2]uint8{5, 3}},
		{name: "smallest f_code", codingType: video.PictureTypeB, fCode: [2]uint8{1, 1}},
		{name: "largest f_code", codingType: video.PictureTypeB, fCode: [2]uint8{9, 9}},
		{name: "frame_pred_frame_dct", codingType: video.PictureTypeB, fCode: [2]uint8{4, 2}, frameOnly: true},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			extension := testExtension(tc.codingType, video.StructureFrame)
			extension.FCode = [2][2]uint8{tc.fCode, tc.fCode}
			extension.FramePredFrameDCT = tc.frameOnly
			r := rand.New(rand.NewPCG(1, uint64(tc.fCode[0])))
			// component returns a value in the range of the f_code, which is
			// half as large for the vertical component of a field vector. The
			// ends of the range are frequent, so that differences wrap around.
			component := func(fCode uint8, half bool) (value int16) {
				limit := 16 << (fCode - 1)
				if half {
					limit /= 2
				}
				switch r.IntN(4) {
				case 0:
					value = int16(-limit)
				case 1:
					value = int16(limit - 1)
				default:
					value = int16(r.IntN(2*limit) - limit)
				}
				return
			}
			for range 200 {
				want := make([]video.Prediction, 90)
				for i := range want {
					p := &want[i]
					p.Field = !tc.frameOnly && r.IntN(2) == 0
					p.Directions = [2]bool{true, false}
					if tc.codingType == video.PictureTypeB {
						p.Directions = [][2]bool{{true, false}, {false, true}, {true, true}}[r.IntN(3)]
					}
					for s, used := range p.Directions {
						for v := range 2 {
							if !used || (v == 1 && !p.Field) {
								continue
							}
							p.Vectors[v][s] = m2vsyntax.MotionVector{X: component(tc.fCode[0], false), Y: component(tc.fCode[1], p.Field)}
							if p.Field {
								p.Selects[v][s] = uint8(r.IntN(2))
							}
						}
					}
				}
				es := video.AppendPredictedSlice([]byte{0xAA}, video.PredictedSlice{
					Row: 7, CodingType: tc.codingType, FCode: extension.FCode, FramePredFrameDCT: tc.frameOnly, QuantiserScaleCode: 3, Predictions: want,
				})
				assert.Equal(t, []byte{0xAA, 0, 0, 1, 7}, es[:5])
				assert.Equal(t, byte(3), es[5]>>3)
				if !assert.Equal(t, want, predictionsOf(t, es[1:], tc.codingType, extension, len(want))) {
					return
				}
			}
		})
	}
}
