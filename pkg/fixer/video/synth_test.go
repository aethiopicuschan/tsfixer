package video_test

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
)

// incrementCodes lists the codes of macroblock_address_increment for 1 to 33
// as printed in table B.1 of ISO/IEC 13818-2, typed in independently of the
// table of the package.
var incrementCodes = []string{
	"1", "011", "010", "0011", "0010", "00011", "00010", "0000111", "0000110",
	"00001011", "00001010", "00001001", "00001000", "00000111", "00000110",
	"0000010111", "0000010110", "0000010101", "0000010100", "0000010011", "0000010010",
	"00000100011", "00000100010", "00000100001", "00000100000",
	"00000011111", "00000011110", "00000011101", "00000011100",
	"00000011011", "00000011010", "00000011001", "00000011000",
}

// incrementEscape is macroblock_escape.
const incrementEscape = "00000001000"

// bitString renders data as a string of the characters 0 and 1.
func bitString(data []byte) (bits string) {
	var b strings.Builder
	for _, v := range data {
		fmt.Fprintf(&b, "%08b", v)
	}
	bits = b.String()
	return
}

// decodedSlice is what decodeCopySlice read from a synthesized slice.
type decodedSlice struct {
	row       int
	quantiser int
	// addresses holds the column of every coded macroblock.
	addresses []int
	// types holds the macroblock_type code of every coded macroblock.
	types []string
	// rest holds the bits behind the last macroblock.
	rest string
}

// decodeCopySlice parses a slice that consists of macroblocks with a zero
// motion vector and no coefficients, the way a decoder would, and fails the
// test if anything else shows up.
func decodeCopySlice(t *testing.T, slice []byte, codingType uint8, framePredFrameDCT bool, macroblocks int) (d decodedSlice) {
	t.Helper()
	if !assert.GreaterOrEqual(t, len(slice), 6) || !assert.Equal(t, []byte{0, 0, 1}, slice[:3]) {
		return
	}
	d.row = int(slice[3])
	bits := bitString(slice[4:])
	take := func(n int) (s string) {
		if !assert.GreaterOrEqual(t, len(bits), n, "slice too short") {
			n = len(bits)
		}
		s, bits = bits[:n], bits[n:]
		return
	}
	expect := func(want string, what string) {
		assert.Equal(t, want, take(len(want)), what)
	}
	_, err := fmt.Sscanf(take(5), "%b", &d.quantiser)
	assert.NoError(t, err)
	expect("0", "extra_bit_slice")
	address := -1
	for range macroblocks {
		increment := 0
		for strings.HasPrefix(bits, incrementEscape) {
			take(len(incrementEscape))
			increment += 33
		}
		found := false
		for value, code := range incrementCodes {
			if strings.HasPrefix(bits, code) {
				take(len(code))
				increment += value + 1
				found = true
				break
			}
		}
		if !assert.True(t, found, "macroblock_address_increment") {
			return
		}
		address += increment
		d.addresses = append(d.addresses, address)
		kinds := []string{"001"}
		if codingType == video.PictureTypeB {
			kinds = []string{"0010", "010"}
		}
		found = false
		for _, kind := range kinds {
			if strings.HasPrefix(bits, kind) {
				d.types = append(d.types, take(len(kind)))
				found = true
				break
			}
		}
		if !assert.True(t, found, "macroblock_type") {
			return
		}
		if !framePredFrameDCT {
			expect("10", "frame_motion_type")
		}
		expect("1", "horizontal motion_code")
		expect("1", "vertical motion_code")
	}
	d.rest = bits
	return
}

func TestAppendCopySlice(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name              string
		codingType        uint8
		backward          bool
		framePredFrameDCT bool
		wantType          string
	}{
		{
			name:       "P picture",
			codingType: video.PictureTypeP,
			wantType:   "001",
		},
		{
			name:       "P picture ignores backward",
			codingType: video.PictureTypeP,
			backward:   true,
			wantType:   "001",
		},
		{
			name:              "P picture with frame_pred_frame_dct",
			codingType:        video.PictureTypeP,
			framePredFrameDCT: true,
			wantType:          "001",
		},
		{
			name:       "B picture forward",
			codingType: video.PictureTypeB,
			wantType:   "0010",
		},
		{
			name:       "B picture backward",
			codingType: video.PictureTypeB,
			backward:   true,
			wantType:   "010",
		},
		{
			name:              "B picture backward with frame_pred_frame_dct",
			codingType:        video.PictureTypeB,
			backward:          true,
			framePredFrameDCT: true,
			wantType:          "010",
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Every width up to 250 macroblocks covers all increment codes
			// and up to seven escapes.
			for width := 1; width <= 250; width++ {
				row := 1 + width%175
				slice := video.AppendCopySlice([]byte{0xEE}, video.CopySlice{
					Row:                row,
					MBWidth:            width,
					CodingType:         tc.codingType,
					Backward:           tc.backward,
					FramePredFrameDCT:  tc.framePredFrameDCT,
					QuantiserScaleCode: uint8(1 + width%31),
				})
				if !assert.Equal(t, byte(0xEE), slice[0]) {
					return
				}
				slice = slice[1:]
				macroblocks := min(width, 2)
				d := decodeCopySlice(t, slice, tc.codingType, tc.framePredFrameDCT, macroblocks)
				wantAddresses := []int{0, width - 1}[:macroblocks]
				wantTypes := []string{tc.wantType, tc.wantType}[:macroblocks]
				ok := assert.Equal(t, row, d.row) &&
					assert.Equal(t, 1+width%31, d.quantiser) &&
					assert.Equal(t, wantAddresses, d.addresses, "width %d", width) &&
					assert.Equal(t, wantTypes, d.types) &&
					assert.Less(t, len(d.rest), 8, "more than padding behind the last macroblock") &&
					assert.NotContains(t, d.rest, "1") &&
					// No start code may be emulated inside the slice.
					assert.Equal(t, 0, bytes.Index(slice, []byte{0, 0, 1})) &&
					assert.Equal(t, 0, bytes.LastIndex(slice, []byte{0, 0, 1}))
				if !ok {
					return
				}
			}
		})
	}
}

func TestAppendCopySlice_Bytes(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name  string
		slice video.CopySlice
		want  []byte
	}{
		{
			// 01010 0 | 1 001 10 1 1 | 00000001000 00000001000 00000100010 001 10 1 1
			name:  "P picture row of 90 macroblocks",
			slice: video.CopySlice{Row: 1, MBWidth: 90, CodingType: video.PictureTypeP, QuantiserScaleCode: 10},
			want:  []byte{0, 0, 1, 0x01, 0x52, 0x6C, 0x04, 0x00, 0x80, 0x44, 0x6C},
		},
		{
			// 01000 0 | 1 010 10 1 1 | 1 010 10 1 1
			name:  "B picture backward row of 2 macroblocks with the default quantiser",
			slice: video.CopySlice{Row: 68, MBWidth: 2, CodingType: video.PictureTypeB, Backward: true},
			want:  []byte{0, 0, 1, 0x44, 0x42, 0xAE, 0xAC},
		},
		{
			// 11111 0 | 1 0010 1 1
			name:  "B picture forward single macroblock with frame_pred_frame_dct",
			slice: video.CopySlice{Row: 175, MBWidth: 1, CodingType: video.PictureTypeB, FramePredFrameDCT: true, QuantiserScaleCode: 31},
			want:  []byte{0, 0, 1, 0xAF, 0xFA, 0x58},
		},
		{
			// 01000 0 | 1 001 01 1 1 1 1 1 1 | 1 001 01 1 1 1 1 1 1
			name:  "P picture row of 2 macroblocks from the bottom field",
			slice: video.CopySlice{Row: 1, MBWidth: 2, CodingType: video.PictureTypeP, Field: 2},
			want:  []byte{0, 0, 1, 0x01, 0x42, 0x5F, 0xE5, 0xFC},
		},
		{
			// 01000 0 | 1 010 01 0 1 1 0 1 1
			name:  "B picture backward single macroblock from the top field",
			slice: video.CopySlice{Row: 2, MBWidth: 1, CodingType: video.PictureTypeB, Backward: true, Field: 1},
			want:  []byte{0, 0, 1, 0x02, 0x42, 0x96, 0xC0},
		},
		{
			// 11111 0 | 1 0010 1 1
			name:  "field copy is not possible with frame_pred_frame_dct",
			slice: video.CopySlice{Row: 175, MBWidth: 1, CodingType: video.PictureTypeB, FramePredFrameDCT: true, QuantiserScaleCode: 31, Field: 2},
			want:  []byte{0, 0, 1, 0xAF, 0xFA, 0x58},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := video.AppendCopySlice(nil, tc.slice)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestAddressIncrement(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name  string
		value int
		want  string
	}{
		{name: "escape", value: 0, want: incrementEscape},
		{name: "1", value: 1, want: incrementCodes[0]},
		{name: "2", value: 2, want: incrementCodes[1]},
		{name: "8", value: 8, want: incrementCodes[7]},
		{name: "15", value: 15, want: incrementCodes[14]},
		{name: "16", value: 16, want: incrementCodes[15]},
		{name: "21", value: 21, want: incrementCodes[20]},
		{name: "22", value: 22, want: incrementCodes[21]},
		{name: "33", value: 33, want: incrementCodes[32]},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			bits, size := video.AddressIncrement(tc.value)
			assert.Equal(t, tc.want, fmt.Sprintf("%0*b", int(size), bits))
		})
	}
}

func TestAppendRepeatPicture(t *testing.T) {
	t.Parallel()

	template := video.PictureCodingExtension{
		FCode:                    [2][2]uint8{{4, 3}, {5, 2}},
		IntraDCPrecision:         2,
		PictureStructure:         video.StructureTop,
		TopFieldFirst:            true,
		ConcealmentMotionVectors: true,
		QScaleType:               true,
		IntraVLCFormat:           true,
		CompositeDisplay:         true,
	}

	testcases := []struct {
		name      string
		picture   video.RepeatPicture
		wantFCode [2][2]uint8
		wantType  string
	}{
		{
			name:      "P picture",
			picture:   video.RepeatPicture{TemporalReference: 14, CodingType: video.PictureTypeP, Extension: template, MBWidth: 90, MBHeight: 68},
			wantFCode: [2][2]uint8{{1, 1}, {15, 15}},
			wantType:  "001",
		},
		{
			name:      "B picture forward",
			picture:   video.RepeatPicture{TemporalReference: 1023, CodingType: video.PictureTypeB, Extension: template, MBWidth: 120, MBHeight: 68},
			wantFCode: [2][2]uint8{{1, 1}, {1, 1}},
			wantType:  "0010",
		},
		{
			name:      "B picture backward",
			picture:   video.RepeatPicture{TemporalReference: 0, CodingType: video.PictureTypeB, Backward: true, Extension: template, MBWidth: 45, MBHeight: 30},
			wantFCode: [2][2]uint8{{1, 1}, {1, 1}},
			wantType:  "010",
		},
		{
			name: "frame_pred_frame_dct of the template is honoured",
			picture: video.RepeatPicture{TemporalReference: 3, CodingType: video.PictureTypeP, MBWidth: 80, MBHeight: 45,
				Extension: video.PictureCodingExtension{PictureStructure: video.StructureFrame, FramePredFrameDCT: true, ProgressiveFrame: true}},
			wantFCode: [2][2]uint8{{1, 1}, {15, 15}},
			wantType:  "001",
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			es := video.AppendRepeatPicture([]byte{0xEE}, tc.picture)[1:]
			elements := video.ScanElements(es, nil, true)
			if !assert.Len(t, elements, 2+tc.picture.MBHeight) {
				return
			}

			assert.Equal(t, video.CodePicture, elements[0].Code)
			header, size, ok := video.ParsePictureHeader(es[elements[0].Start+4 : elements[0].End])
			assert.True(t, ok)
			assert.Equal(t, elements[0].End-elements[0].Start-4, size)
			assert.Equal(t, video.PictureHeader{TemporalReference: tc.picture.TemporalReference, CodingType: tc.picture.CodingType, VBVDelay: 0xFFFF}, header)

			assert.Equal(t, video.CodeExtension, elements[1].Code)
			extension, size, ok := video.ParsePictureCodingExtension(es[elements[1].Start+4 : elements[1].End])
			assert.True(t, ok)
			assert.Equal(t, elements[1].End-elements[1].Start-4, size)
			want := tc.picture.Extension
			want.FCode = tc.wantFCode
			want.PictureStructure = video.StructureFrame
			want.ConcealmentMotionVectors = false
			want.CompositeDisplay = false
			assert.Equal(t, want, extension)

			for i, e := range elements[2:] {
				d := decodeCopySlice(t, es[e.Start:e.End], tc.picture.CodingType, want.FramePredFrameDCT, 2)
				assert.Equal(t, i+1, d.row)
				assert.Equal(t, []int{0, tc.picture.MBWidth - 1}, d.addresses)
				assert.Equal(t, []string{tc.wantType, tc.wantType}, d.types)
				assert.NotContains(t, d.rest, "1")
			}
		})
	}
}

func TestAppendRepeatPicture_Field(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name    string
		picture video.RepeatPicture
		// wantBits is the number of bits of one macroblock.
		wantBits int
	}{
		{
			name:     "P picture from the bottom field",
			picture:  video.RepeatPicture{TemporalReference: 5, CodingType: video.PictureTypeP, MBWidth: 90, MBHeight: 68, Field: 2},
			wantBits: 12,
		},
		{
			name:     "B picture forward from the bottom field",
			picture:  video.RepeatPicture{TemporalReference: 5, CodingType: video.PictureTypeB, MBWidth: 90, MBHeight: 68, Field: 2},
			wantBits: 13,
		},
		{
			name:     "B picture backward from the top field",
			picture:  video.RepeatPicture{TemporalReference: 5, CodingType: video.PictureTypeB, Backward: true, MBWidth: 120, MBHeight: 68, Field: 1},
			wantBits: 12,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			picture := tc.picture
			picture.Extension = testExtension(picture.CodingType, video.StructureFrame)
			es := video.AppendRepeatPicture(nil, picture)
			elements := video.ScanElements(es, nil, true)
			if !assert.Len(t, elements, 2+picture.MBHeight) {
				return
			}
			extension, _, ok := video.ParsePictureCodingExtension(es[elements[1].Start+4 : elements[1].End])
			assert.True(t, ok)
			for i, e := range elements[2:] {
				// Every macroblock of the row is coded.
				assert.Equal(t, video.AppendCopySlice(nil, video.CopySlice{
					Row: i + 1, MBWidth: picture.MBWidth, CodingType: picture.CodingType, Backward: picture.Backward, Field: picture.Field,
				}), es[e.Start:e.End])
				assert.Equal(t, 4+(6+tc.wantBits*picture.MBWidth+7)/8, e.End-e.Start)
				slice, err := video.CheckSlice(picture.CodingType, extension, picture.MBWidth, es[e.Start+4:e.End])
				assert.NoError(t, err)
				assert.Zero(t, slice.FirstColumn)
				assert.Equal(t, picture.MBWidth-1, slice.LastColumn)
			}

			// A template that rules out field prediction gets the frame copy.
			picture.Extension.FramePredFrameDCT = true
			picture.Extension.ProgressiveFrame = true
			field := video.AppendRepeatPicture(nil, picture)
			picture.Field = 0
			assert.Equal(t, video.AppendRepeatPicture(nil, picture), field)
		})
	}
}
