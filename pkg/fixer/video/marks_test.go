package video_test

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

// tightStream returns three groups of pictures whose slices carry no zero
// stuffing, with change applied to the spec of picture index.
func tightStream(index int, change func(spec *frameSpec)) (s *testStream) {
	specs := gops(3)
	for i := range specs {
		specs[i].tight = true
	}
	if change != nil {
		change(&specs[index])
	}
	s = buildStream(specs, 1)
	return
}

// pictureSlice returns the usual slice of a row of a picture of the given
// type (see codedPicture).
func pictureSlice(codingType uint8, row int, quantiser uint8) (es []byte) {
	if codingType == video.PictureTypeI {
		es = intraSlice(row, testMBWidth, quantiser)
		return
	}
	es = video.AppendCopySlice(nil, video.CopySlice{Row: row, MBWidth: testMBWidth, CodingType: codingType, QuantiserScaleCode: quantiser})
	return
}

func TestFix_StrayStartCode(t *testing.T) {
	t.Parallel()

	const index = 6
	for _, code := range []byte{0xB0, 0xB1, video.CodeUserData, 0xB4, video.CodeExtension, 0xB6, 0xB9, 0xC7, 0xFF} {
		for _, front := range []bool{true, false} {
			// In front of the first slice only user data and extensions
			// may stand, behind slices neither.
			allowed := front && (code == video.CodeUserData || code == video.CodeExtension)
			t.Run(fmt.Sprintf("%02X/front=%v", code, front), func(t *testing.T) {
				t.Parallel()

				// The data of the element is a sequence_display_extension
				// by its identifier, so that an extension is no other one.
				stray := []byte{0, 0, 1, code, 0x21, 0x22, 0x33}
				s := tightStream(index, func(spec *frameSpec) {
					spec.slice = func(row int, quantiser uint8) (es []byte) {
						if front && row == 1 {
							es = append(es, stray...)
						}
						es = append(es, intraSlice(row, testMBWidth, quantiser)...)
						if !front && row == 7 {
							es = append(es, stray...)
						}
						return
					}
				})
				assessments := video.Assess(videoUnits(t, s.data))
				if !assert.Len(t, assessments, len(s.pictures)) {
					return
				}
				assert.Equal(t, !allowed, assessments[index].Damaged)
				for _, fixer := range allFixers() {
					out := fix(t, fixer, s.data)
					pes, err := tstest.PESOf(out, testVideoPID)
					if !assert.NoError(t, err, fixer.Name()) || !assert.Len(t, pes, len(s.pictures), fixer.Name()) {
						continue
					}
					payload := pes[index].Payload
					assert.Equal(t, allowed, bytes.Contains(payload, stray), fixer.Name())
					assert.Equal(t, allRows(), rowsOf(payload), fixer.Name())
					for _, row := range allRows() {
						assert.Equal(t, sliceBytes(s.pictures[index], row), sliceBytes(payload, row), "%s: row %d", fixer.Name(), row)
					}
					for i := index + 1; i < len(pes); i++ {
						assert.Equal(t, s.pictures[i], pes[i].Payload, "%s: picture %d", fixer.Name(), i)
					}
				}
			})
		}
	}
}

func TestAssess_Spliced(t *testing.T) {
	t.Parallel()

	const index = 9
	// marker is the zero stuffing the Trim fixer writes where it removed
	// something.
	marker := make([]byte, video.TrimStuffing)
	// nextPicture is the header of another picture in the same PES packet.
	nextPicture := video.AppendPictureCodingExtension(
		video.AppendPictureHeader(nil, video.PictureHeader{TemporalReference: 3, CodingType: video.PictureTypeB, VBVDelay: 0xFFFF}),
		testExtension(video.PictureTypeB, video.StructureFrame))
	testCases := []struct {
		name string
		// rows lists the rows of the picture, last the row behind whose
		// slice marked puts the marker and suffix what follows the slices.
		rows   []int
		last   int
		marked bool
		suffix []byte
		// broken is the row that is given up, or 0.
		broken int
	}{
		{
			name:   "a slice followed by one three rows below",
			rows:   append(rowRange(1, 5), rowRange(9, 16)...),
			last:   5,
			broken: 5,
		},
		{
			name:   "the same where the Trim fixer removed the rows",
			rows:   append(rowRange(1, 5), rowRange(9, 16)...),
			last:   5,
			marked: true,
		},
		{
			name: "a slice followed by the one of the next row",
			rows: allRows(),
			last: 5,
		},
		{
			name:   "a slice that is not in the last row followed by another picture",
			rows:   rowRange(1, 12),
			last:   12,
			suffix: nextPicture,
			broken: 12,
		},
		{
			name:   "the same where the Trim fixer removed the rows",
			rows:   rowRange(1, 12),
			last:   12,
			marked: true,
			suffix: nextPicture,
		},
		{
			name:   "the last row followed by another picture",
			rows:   allRows(),
			last:   16,
			suffix: nextPicture,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := tightStream(index, func(spec *frameSpec) {
				spec.rowList = tc.rows
				spec.suffix = tc.suffix
				spec.slice = func(row int, quantiser uint8) (es []byte) {
					es = pictureSlice(spec.codingType, row, quantiser)
					if tc.marked && row == tc.last {
						es = append(es, marker...)
					}
					return
				}
			})
			assessments := video.Assess(videoUnits(t, s.data))
			if !assert.Len(t, assessments, len(s.pictures)) || !assert.NotEmpty(t, assessments[index].Pictures) {
				return
			}
			for i, ok := range assessments[index].Pictures[0].Rows {
				row := i + 1
				present := bytes.Contains(s.pictures[index], []byte{0, 0, 1, byte(row)})
				assert.Equal(t, present && row != tc.broken, ok, "row %d", row)
			}
		})
	}
}

func TestTrim_Marks(t *testing.T) {
	t.Parallel()

	const index = 9
	testCases := []struct {
		name string
		// stream returns the damaged stream.
		stream func() (data []byte)
		// rows lists the rows of picture index that stay.
		rows []int
	}{
		{
			name: "a slice joined to one three rows below",
			stream: func() (data []byte) {
				data = tightStream(index, func(spec *frameSpec) {
					spec.rowList = append(rowRange(1, 5), rowRange(9, 16)...)
				}).data
				return
			},
			rows: append(rowRange(1, 4), rowRange(9, 16)...),
		},
		{
			// The first row is short and given up, the next two are lost
			// without a gap, and so is the next picture: the unit is not
			// coherent, and only the removed slice in front holds the
			// fourth row to the picture.
			name: "the first rows removed in front of a picture that is not coherent",
			stream: func() (data []byte) {
				s := tightStream(index, func(spec *frameSpec) {
					spec.rowList = append([]int{1}, rowRange(4, 16)...)
					spec.short = 1
				})
				data = tstest.Drop(s.data, packetRange(s.first[index+1], s.audio[index+1])...)
				return
			},
			rows: rowRange(4, 16),
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			once := fix(t, video.NewTrim(), tc.stream())
			es, err := tstest.ES(once, testVideoPID)
			assert.NoError(t, err)
			pes, err := tstest.PESOf(once, testVideoPID)
			if assert.NoError(t, err) && assert.Greater(t, len(pes), index) {
				assert.Equal(t, tc.rows, rowsOf(pes[index].Payload))
			}
			twice := fix(t, video.NewTrim(), once)
			again, err := tstest.ES(twice, testVideoPID)
			assert.NoError(t, err)
			assert.True(t, bytes.Equal(es, again), "the second pass changed the stream")
		})
	}
}

// packetRange returns the indices from first up to but not including last.
func packetRange(first int, last int) (indices []int) {
	for i := first; i < last; i++ {
		indices = append(indices, i)
	}
	return
}

func TestFix_IdempotentWithoutStuffing(t *testing.T) {
	t.Parallel()

	// The fat I picture spans some hundred packets. Losses of 16 packets
	// leave no gap; losses of one packet do.
	s := tightStream(6, func(spec *frameSpec) {
		spec.fat = true
	})
	video := tstest.PacketsOf(s.data, testVideoPID)
	first := s.first[6]
	start := 0
	for video[start] != first {
		start++
	}
	for _, fixer := range allFixers() {
		for offset := 1; offset < 200; offset += 7 {
			for _, size := range []int{1, 16} {
				t.Run(fmt.Sprintf("%s/%d+%d", fixer.Name(), offset, size), func(t *testing.T) {
					t.Parallel()

					damaged := tstest.DropOf(s.data, testVideoPID, start+offset, start+offset+size)
					once := fix(t, fixer, damaged)
					twice := fix(t, fixer, once)
					assert.True(t, bytes.Equal(once, twice), "the second pass changed the stream")
				})
			}
		}
	}
}
