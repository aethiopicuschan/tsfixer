package video_test

import (
	"bytes"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

// renumbered returns a picture with its temporal_reference moved by shift.
func renumbered(es []byte, shift int) (out []byte) {
	out = es
	if shift == 0 {
		return
	}
	out = bytes.Clone(es)
	i := bytes.Index(out, []byte{0, 0, 1, video.CodePicture}) + 4
	number := int(out[i])<<2 | int(out[i+1])>>6
	number += shift
	out[i], out[i+1] = byte(number>>2), out[i+1]&0x3F|byte(number<<6)
	return
}

// elementsOf returns the start codes of es up to the first slice.
func elementsOf(es []byte) (codes []byte) {
	for _, e := range video.ScanElements(es, nil, true) {
		if e.Code >= 0x01 && e.Code <= 0xAF {
			break
		}
		codes = append(codes, e.Code)
	}
	return
}

// recodedHeader checks the headers of an I picture that became a P picture
// and returns its picture_coding_extension.
func recodedHeader(t *testing.T, es []byte, temporalReference int) (extension video.PictureCodingExtension) {
	t.Helper()
	// The sequence header stays and the group header is gone.
	assert.Equal(t, []byte{video.CodeSequence, video.CodeExtension, video.CodePicture, video.CodeExtension}, elementsOf(es))
	at := bytes.Index(es, []byte{0, 0, 1, video.CodePicture})
	header, _, ok := video.ParsePictureHeader(es[at+4:])
	assert.True(t, ok)
	assert.Equal(t, uint8(video.PictureTypeP), header.CodingType)
	assert.Equal(t, temporalReference, header.TemporalReference)
	at += bytes.Index(es[at:], []byte{0, 0, 1, video.CodeExtension})
	extension, _, ok = video.ParsePictureCodingExtension(es[at+4:])
	assert.True(t, ok)
	return
}

// checkRecoded asserts that es is the I picture original turned into a P
// picture, with copies in the rows of lost.
func checkRecoded(t *testing.T, original []byte, es []byte, spec frameSpec, shift int, lost []int) {
	t.Helper()
	if !assert.Equal(t, allRows(), rowsOf(es)) {
		return
	}
	extension := recodedHeader(t, es, spec.temporalReference+shift)
	before := testExtension(video.PictureTypeI, video.StructureFrame)
	for _, row := range allRows() {
		got := sliceBytes(es, row)
		if slices.Contains(lost, row) {
			want := video.AppendCopySlice(nil, video.CopySlice{
				Row: row, MBWidth: testMBWidth, CodingType: video.PictureTypeP, QuantiserScaleCode: original[sliceOffset(original, 1)+4] >> 3,
			})
			assert.Equal(t, want, got, "row %d", row)
			continue
		}
		from := sliceBytes(original, row)
		old, err := video.CheckSlice(video.PictureTypeI, before, testMBWidth, from[4:])
		assert.NoError(t, err)
		new, err := video.CheckSlice(video.PictureTypeP, extension, testMBWidth, got[4:])
		if !assert.NoError(t, err, "row %d", row) || !assert.Len(t, new.Macroblocks, len(old.Macroblocks)) {
			return
		}
		for i := range old.Macroblocks {
			a, b := old.Macroblocks[i], new.Macroblocks[i]
			assert.True(t, b.Intra)
			// The type takes 1 bit in an I picture and 5 in a P picture;
			// everything behind it is the same.
			assert.Equal(t, a.End-a.Start+4, b.End-b.Start)
			assert.Equal(t, bitsOf(from[4:], a.Start+2, a.End), bitsOf(got[4:], b.Start+6, b.End), "row %d, macroblock %d", row, i)
		}
	}
}

// bitsOf returns the bits of data from position from up to position to.
func bitsOf(data []byte, from int, to int) (bits []byte) {
	for i := from; i < to; i++ {
		bits = append(bits, data[i>>3]>>(7-i&7)&1)
	}
	return
}

// The macroblocks of an I picture come in two types, its slices may begin
// anywhere in a row, and it may have vectors for the concealment.
func TestRecode_Syntax(t *testing.T) {
	t.Parallel()

	// coded returns the macroblocks of a row in two slices, with the types
	// of an I or of a P picture.
	coded := func(codingType uint8, concealment bool, row int, quantiser uint8) (es []byte) {
		for _, columns := range [][2]int{{0, 4}, {4, testMBWidth}} {
			fields := []video.BitField{bit(uint32(quantiser), 5), bit(0, 1)}
			for column := columns[0]; column < columns[1]; column++ {
				increment := 1
				if column == columns[0] {
					increment += column
				}
				bits, size := video.AddressIncrement(increment)
				fields = append(fields, bit(bits, size))
				quantised := column%3 == 1
				switch {
				case codingType == video.PictureTypeI && quantised:
					fields = append(fields, bit(1, 2))
				case codingType == video.PictureTypeI:
					fields = append(fields, bit(1, 1))
				case quantised:
					fields = append(fields, bit(1, 6))
				default:
					fields = append(fields, bit(3, 5))
				}
				fields = append(fields, bit(uint32(column&1), 1)) // dct_type
				if quantised {
					fields = append(fields, bit(uint32(column%31+1), 5))
				}
				if concealment {
					fields = append(fields, bit(1, 1), bit(1, 1), bit(1, 1)) // zero differences, marker_bit
				}
				for range 4 {
					fields = append(fields, bit(4, 3), bit(2, 2))
				}
				for range 2 {
					fields = append(fields, bit(0, 2), bit(2, 2))
				}
			}
			es = video.WriteBits(append(es, 0, 0, 1, byte(row)), fields...)
		}
		return
	}

	for _, concealment := range []bool{false, true} {
		name := "plain"
		if concealment {
			name = "concealment motion vectors"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			specs := gops(3)
			specs[6].slice = func(row int, quantiser uint8) (es []byte) {
				es = coded(video.PictureTypeI, concealment, row, quantiser)
				return
			}
			fCode := [2]uint8{1, 1}
			if concealment {
				fCode = [2]uint8{4, 3}
				specs[6].extend = func(e *video.PictureCodingExtension) {
					e.ConcealmentMotionVectors = true
					e.FCode[0] = fCode
				}
			}
			s := buildStream(specs, 2)
			damaged := s.dropRows(6, 3, 5)
			for _, fixer := range []types.Fixer{video.NewSlice(), video.NewMV(), video.NewAuto()} {
				out := fix(t, fixer, damaged)
				checkStream(t, damaged, out, 0)
				es := videoUnits(t, out)[6].Payload
				extension := recodedHeader(t, es, 8)
				assert.Equal(t, concealment, extension.ConcealmentMotionVectors)
				if concealment || fixer.Name() == "slice" {
					assert.Equal(t, fCode, extension.FCode[0])
				}
				for row := 1; row <= testMBHeight; row++ {
					if row >= 3 && row <= 5 {
						continue
					}
					var got []byte
					for _, e := range video.ScanElements(es, nil, true) {
						if int(e.Code) == row {
							got = append(got, bytes.TrimRight(es[e.Start:e.End], "\x00")...)
						}
					}
					quantiser := uint8((6*7+row)%31 + 1)
					var want []byte
					expected := coded(video.PictureTypeP, concealment, row, quantiser)
					for _, e := range video.ScanElements(expected, nil, true) {
						want = append(want, bytes.TrimRight(expected[e.Start:e.End], "\x00")...)
					}
					assert.Equal(t, want, got, "row %d", row)
				}
			}
		})
	}
}

// A slice may begin so far to the right that its first macroblock needs an
// escape code.
func TestAppendIntraSlice_Escape(t *testing.T) {
	t.Parallel()

	const width = 90
	for _, first := range []int{0, 1, 32, 33, 34, 65, 66, 67, 89} {
		coded := func(kind video.BitField) (es []byte) {
			fields := []video.BitField{bit(5, 5), bit(0, 1)}
			for column := first; column < width; column++ {
				increment := 1
				if column == first {
					increment += first
				}
				for ; increment > 33; increment -= 33 {
					bits, size := video.AddressIncrement(0)
					fields = append(fields, bit(bits, size))
				}
				bits, size := video.AddressIncrement(increment)
				fields = append(fields, bit(bits, size), kind, bit(0, 1))
				for range 4 {
					fields = append(fields, bit(4, 3), bit(2, 2))
				}
				for range 2 {
					fields = append(fields, bit(0, 2), bit(2, 2))
				}
			}
			es = video.WriteBits([]byte{0, 0, 1, 7}, fields...)
			return
		}
		data := coded(bit(1, 1))[4:]
		slice, err := video.CheckSlice(video.PictureTypeI, testExtension(video.PictureTypeI, video.StructureFrame), width, data)
		assert.NoError(t, err)
		assert.Equal(t, coded(bit(3, 5)), video.AppendIntraSlice(nil, 7, data, &slice), "first column %d", first)
	}
}

// The lost rows of an I picture follow the motion of the P picture in front
// of it, which also decides whether they are replaced at all.
func TestRecode_Motion(t *testing.T) {
	t.Parallel()

	const p, i = 3, 6
	testcases := []struct {
		name   string
		motion int
		first  int
		last   int
		// frozen lists the fixers that replace the picture as a whole.
		frozen []string
	}{
		{name: "small gap", motion: 16, first: 6, last: 8},
		{name: "most of the rows in a still scene", motion: 0, first: 2, last: 16, frozen: []string{"mv"}},
		{name: "more than half of the rows in a moving scene", motion: 16, first: 6, last: 14, frozen: []string{"mv", "auto"}},
		{name: "quarter of the rows in a fast scene", motion: 40, first: 6, last: 9, frozen: []string{"auto"}},
		{name: "intra coded picture in front", motion: -1, first: 6, last: 8, frozen: []string{"auto"}},
	}

	for _, tc := range testcases {
		for _, fixer := range []types.Fixer{video.NewMV(), video.NewAuto()} {
			t.Run(tc.name+"/"+fixer.Name(), func(t *testing.T) {
				t.Parallel()

				s := movingStream(p, tc.motion)
				damaged := s.dropRows(i, tc.first, tc.last)
				out := fix(t, fixer, damaged)
				checkStream(t, damaged, out, 0)
				if slices.Contains(tc.frozen, fixer.Name()) {
					assert.True(t, bytes.Equal(fix(t, video.NewFreeze(), damaged), out), "output differs from the one of the freeze fixer")
					return
				}
				units := videoUnits(t, out)
				if !assert.Len(t, units, len(s.pictures)) {
					return
				}
				es := units[i].Payload
				extension := recodedHeader(t, es, 8)
				assert.Equal(t, allRows(), rowsOf(es))
				for row := tc.first; row <= tc.last; row++ {
					want := make([]video.Prediction, testMBWidth)
					for column := range want {
						// The vector must not point out of the picture.
						want[column] = forward(int16(min(max(tc.motion, 0), 32*(testMBWidth-1-column))), 0)
					}
					assert.Equal(t, want, predictionsOf(t, sliceBytes(es, row), video.PictureTypeP, extension, testMBWidth), "row %d", row)
				}
				// The rest of the group stays and continues the numbering, and
				// the next group is not touched.
				for n := range units {
					shift := 0
					if n > i && n < 12 {
						shift = 6
					}
					if n != i {
						assert.Equal(t, renumbered(s.pictures[n], shift), units[n].Payload, "picture %d", n)
					}
				}
			})
		}
	}
}

// Pictures that are repaired or replaced behind a recoded I picture continue
// its numbering.
func TestRecode_FurtherDamage(t *testing.T) {
	t.Parallel()

	s := buildStream(gops(3), 2)
	packets := s.rowPackets(6, 3, 5)
	packets = append(packets, s.rowPackets(8, 3, 5)...)
	packets = append(packets, s.first[9]) // the headers of the P picture
	out := fix(t, video.NewSlice(), tstest.Drop(s.data, packets...))
	var numbers []int
	for _, u := range videoUnits(t, out) {
		at := bytes.Index(u.Payload, []byte{0, 0, 1, video.CodePicture})
		header, _, ok := video.ParsePictureHeader(u.Payload[at+4:])
		assert.True(t, ok)
		numbers = append(numbers, header.TemporalReference)
	}
	assert.Equal(t, []int{2, 0, 1, 5, 3, 4, 8, 6, 7, 11, 9, 10, 2, 0, 1, 5, 3, 4}, numbers)
}

// An I picture cannot be turned into a P picture if the picture in front of it
// is not the original one, or has another format.
func TestRecode_Impossible(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name   string
		damage func(s *testStream) (data []byte)
	}{
		{
			name: "reference picture is lost",
			damage: func(s *testStream) (data []byte) {
				data = tstest.Drop(s.data, append([]int{s.first[3]}, s.rowPackets(6, 3, 5)...)...)
				return
			},
		},
		{
			name: "no row is left",
			damage: func(s *testStream) (data []byte) {
				data = s.dropRows(6, 1, 16)
				return
			},
		},
		{
			name: "headers are lost",
			damage: func(s *testStream) (data []byte) {
				data = tstest.Drop(s.data, s.first[6])
				return
			},
		},
	}

	for _, tc := range testcases {
		for _, fixer := range []types.Fixer{video.NewSlice(), video.NewMV(), video.NewAuto()} {
			t.Run(tc.name+"/"+fixer.Name(), func(t *testing.T) {
				t.Parallel()

				damaged := tc.damage(buildStream(gops(3), 2))
				assert.True(t, bytes.Equal(fix(t, video.NewFreeze(), damaged), fix(t, fixer, damaged)), "output differs from the one of the freeze fixer")
			})
		}
	}
}
