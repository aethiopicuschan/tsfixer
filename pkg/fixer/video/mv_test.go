package video_test

import (
	"slices"
	"testing"

	"github.com/aethiopicuschan/m2vsyntax"
	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
)

// vector is a shorthand for a m2vsyntax.MotionVector.
func vector(x int16, y int16) (v m2vsyntax.MotionVector) {
	v = m2vsyntax.MotionVector{X: x, Y: y}
	return
}

// forward returns a frame prediction from the forward reference picture.
func forward(x int16, y int16) (p video.Prediction) {
	p.Directions[m2vsyntax.Forward] = true
	p.Vectors[0][m2vsyntax.Forward] = vector(x, y)
	return
}

// backward returns a frame prediction from the backward reference picture.
func backward(x int16, y int16) (p video.Prediction) {
	p.Directions[m2vsyntax.Backward] = true
	p.Vectors[0][m2vsyntax.Backward] = vector(x, y)
	return
}

// row returns the predictions of a row that are all p.
func row(p video.Prediction) (predictions []video.Prediction) {
	predictions = slices.Repeat([]video.Prediction{p}, testMBWidth)
	return
}

// with returns a copy of predictions with the one at column replaced.
func with(predictions []video.Prediction, column int, p video.Prediction) (out []video.Prediction) {
	out = slices.Clone(predictions)
	out[column] = p
	return
}

func TestMV(t *testing.T) {
	t.Parallel()

	fixer := video.NewMV()
	assert.Equal(t, types.TypeVideo, fixer.Type())
	assert.Equal(t, "mv", fixer.Name())
	assert.NotEmpty(t, fixer.Description())
}

// Where nothing moves, the fixer does exactly what the Slice fixer does.
func TestMV_Still(t *testing.T) {
	t.Parallel()

	for _, tc := range slices.Concat(scenarios, freezeScenarios) {
		if tc.recoded != nil {
			// The P picture announces the range of its vectors here even if
			// it has none.
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			damaged := tc.damage(tc.stream())
			assert.True(t, string(fix(t, video.NewSlice(), damaged)) == string(fix(t, video.NewMV(), damaged)), "output differs from the one of the slice fixer")
		})
	}
}

func TestMV_Fix(t *testing.T) {
	t.Parallel()

	field := video.Prediction{Directions: [2]bool{true, false}, Field: true}
	field.Vectors[0][0], field.Vectors[1][0] = vector(-8, 6), vector(-10, 4)
	field.Selects[0][0] = 1
	// What is left of it in the first column, where it must not point left.
	fieldEdge := field
	fieldEdge.Vectors[0][0].X, fieldEdge.Vectors[1][0].X = 0, 0
	both := video.Prediction{Directions: [2]bool{true, true}}
	both.Vectors[0] = [2]m2vsyntax.MotionVector{vector(-4, 2), vector(8, -4)}
	bothEdge := both
	bothEdge.Vectors[0][1].X = 0
	dualPrime := video.Prediction{Directions: [2]bool{true, false}, Field: true}
	dualPrime.Vectors[0][0], dualPrime.Vectors[1][0] = vector(0, 2), vector(0, 2)
	dualPrime.Selects[1][0] = 1

	// raw returns a slice of a P picture whose macroblocks are all made of fields.
	raw := func(fields ...video.BitField) (slice func(row int, quantiser uint8) (es []byte)) {
		slice = func(row int, quantiser uint8) (es []byte) {
			bits := []video.BitField{bit(uint32(quantiser), 5), bit(0, 1)}
			for range testMBWidth {
				bits = append(bits, fields...)
			}
			es = video.WriteBits([]byte{0, 0, 1, byte(row)}, bits...)
			return
		}
		return
	}
	intra := []video.BitField{bit(1, 1), bit(3, 5), bit(0, 1)}
	for range 4 {
		intra = append(intra, bit(4, 3), bit(2, 2))
	}
	for range 2 {
		intra = append(intra, bit(0, 2), bit(2, 2))
	}

	testcases := []struct {
		name string
		// picture is the index of the damaged picture: 9 is a P picture, 7 a
		// B picture nearer to its forward and 8 one nearer to its backward
		// reference picture.
		picture int
		// motion returns the predictions of the rows of the picture.
		motion func(row int) (predictions []video.Prediction)
		// slice returns the slices of the picture if motion is nil.
		slice func(row int, quantiser uint8) (es []byte)
		// first and last are the rows that are lost.
		first int
		last  int
		// want holds the predictions of the lost rows; nil means that they
		// are what the Slice fixer makes of them.
		want func(row int) (predictions []video.Prediction)
	}{
		{
			name:    "pan",
			picture: 9,
			motion: func(int) (predictions []video.Prediction) {
				predictions = row(forward(-8, 0))
				return
			},
			first: 6,
			last:  8,
			want: func(int) (predictions []video.Prediction) {
				// The first column must not point out of the picture.
				predictions = with(row(forward(-8, 0)), 0, forward(0, 0))
				return
			},
		},
		{
			name:    "scroll at the upper edge",
			picture: 9,
			motion: func(int) (predictions []video.Prediction) {
				predictions = row(forward(0, -30))
				return
			},
			first: 1,
			last:  2,
			want: func(r int) (predictions []video.Prediction) {
				predictions = row(forward(0, int16(max(-30, -32*(r-1)))))
				return
			},
		},
		{
			name:    "scroll at the lower edge",
			picture: 9,
			motion: func(int) (predictions []video.Prediction) {
				predictions = row(forward(0, 30))
				return
			},
			first: 15,
			last:  16,
			want: func(r int) (predictions []video.Prediction) {
				predictions = row(forward(0, int16(min(30, 32*(16-r)))))
				return
			},
		},
		{
			name:    "field prediction",
			picture: 9,
			motion: func(int) (predictions []video.Prediction) {
				predictions = row(field)
				return
			},
			first: 6,
			last:  6,
			want: func(int) (predictions []video.Prediction) {
				predictions = with(row(field), 0, fieldEdge)
				return
			},
		},
		{
			name:    "dual prime becomes a field prediction",
			picture: 9,
			// All macroblocks are "MC, not coded" with the vector (0, 2). It
			// is coded in the first one; the others have no difference to it.
			slice: func(row int, quantiser uint8) (es []byte) {
				bits := []video.BitField{bit(uint32(quantiser), 5), bit(0, 1)}
				for column := range testMBWidth {
					bits = append(bits, bit(1, 1), bit(1, 3), bit(3, 2), bit(1, 1), bit(0, 1))
					if column == 0 {
						bits = append(bits, bit(2, 3), bit(1, 1)) // difference 2
					} else {
						bits = append(bits, bit(1, 1)) // difference 0
					}
					bits = append(bits, bit(2, 2)) // dmvector 1
				}
				es = video.WriteBits([]byte{0, 0, 1, byte(row)}, bits...)
				return
			},
			first: 6,
			last:  7,
			want: func(int) (predictions []video.Prediction) {
				predictions = row(dualPrime)
				return
			},
		},
		{
			name:    "bidirectional prediction",
			picture: 7,
			motion: func(int) (predictions []video.Prediction) {
				predictions = row(both)
				return
			},
			first: 6,
			last:  7,
			want: func(int) (predictions []video.Prediction) {
				predictions = row(both)
				// The forward vector points left in the first column, the
				// backward one right in the last.
				predictions[0].Vectors[0][0].X = 0
				predictions[testMBWidth-1] = bothEdge
				return
			},
		},
		{
			name:    "backward vectors of the same motion as forward ones",
			picture: 8,
			// The reference pictures are two periods before and one behind.
			// Above, half of the macroblocks use the one, half the other.
			motion: func(int) (predictions []video.Prediction) {
				predictions = row(backward(0, -5))
				for column := 0; column < testMBWidth; column += 2 {
					predictions[column] = forward(0, 10)
				}
				return
			},
			first: 6,
			last:  6,
			want: func(int) (predictions []video.Prediction) {
				// All agree, so the first neighbour is taken: the one two
				// columns to the left, or the first of the row.
				for column := range testMBWidth {
					p := forward(0, 10)
					if first := max(column-2, 0); first%2 == 1 {
						p = backward(0, -5)
					}
					predictions = append(predictions, p)
				}
				return
			},
		},
		{
			name:    "an odd one out is ignored",
			picture: 9,
			motion: func(int) (predictions []video.Prediction) {
				predictions = with(row(forward(0, 12)), 3, forward(40, -20))
				return
			},
			first: 6,
			last:  8,
			want: func(int) (predictions []video.Prediction) {
				predictions = row(forward(0, 12))
				return
			},
		},
		{
			name:    "motion of half a sample in a still scene",
			picture: 9,
			motion: func(r int) (predictions []video.Prediction) {
				predictions = row(forward(0, int16(r%2)))
				return
			},
			first: 6,
			last:  7,
		},
		{
			name:    "intra coded neighbours",
			picture: 9,
			slice:   raw(intra...),
			first:   6,
			last:    8,
		},
		{
			name:    "every row but the first is lost",
			picture: 8,
			motion: func(int) (predictions []video.Prediction) {
				predictions = row(forward(0, 20))
				return
			},
			first: 2,
			last:  16,
			want: func(r int) (predictions []video.Prediction) {
				predictions = row(forward(0, int16(min(20, 32*(16-r)))))
				return
			},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			specs := gops(3)
			spec := &specs[tc.picture]
			extension := testExtension(spec.codingType, video.StructureFrame)
			spec.slice = tc.slice
			if tc.motion != nil {
				spec.slice = func(row int, quantiser uint8) (es []byte) {
					es = video.AppendPredictedSlice(nil, video.PredictedSlice{
						Row: row, CodingType: spec.codingType, FCode: extension.FCode, QuantiserScaleCode: quantiser, Predictions: tc.motion(row),
					})
					return
				}
			}
			s := buildStream(specs, 2)
			damaged := s.dropRows(tc.picture, tc.first, tc.last)
			out := fix(t, video.NewMV(), damaged)
			checkStream(t, damaged, out, 0)
			if tc.want == nil {
				assert.True(t, string(fix(t, video.NewSlice(), damaged)) == string(out), "output differs from the one of the slice fixer")
				return
			}
			units := videoUnits(t, out)
			if !assert.Len(t, units, len(s.pictures)) {
				return
			}
			for i, u := range units {
				if i != tc.picture {
					assert.Equal(t, s.pictures[i], u.Payload, "picture %d", i)
					continue
				}
				if !assert.Equal(t, allRows(), rowsOf(u.Payload)) {
					return
				}
				for _, r := range allRows() {
					es := sliceBytes(u.Payload, r)
					if r < tc.first || r > tc.last {
						assert.Equal(t, sliceBytes(s.pictures[i], r), es, "row %d", r)
						continue
					}
					assert.Equal(t, tc.want(r), predictionsOf(t, es, spec.codingType, extension, testMBWidth), "row %d", r)
				}
			}
		})
	}
}
