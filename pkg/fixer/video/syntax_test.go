package video_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
)

// sliceData returns the bytes of a slice behind its start code: a slice
// header with quantiser_scale_code 8 followed by fields.
func sliceData(fields ...video.BitField) (data []byte) {
	data = video.WriteBits(nil, append([]video.BitField{bit(8, 5), bit(0, 1)}, fields...)...)
	return
}

// emptyIntra lists the bits of an intra coded macroblock without any
// coefficient, at the given macroblock_address_increment code, for a picture
// without frame_pred_frame_dct.
func emptyIntra(increment video.BitField) (fields []video.BitField) {
	fields = []video.BitField{increment, bit(1, 1), bit(0, 1)}
	for range 4 {
		fields = append(fields, bit(4, 3), bit(2, 2))
	}
	for range 2 {
		fields = append(fields, bit(0, 2), bit(2, 2))
	}
	return
}

// repeatFields returns fields n times.
func repeatFields(n int, fields ...video.BitField) (out []video.BitField) {
	for range n {
		out = append(out, fields...)
	}
	return
}

func TestCheckSlice(t *testing.T) {
	t.Parallel()

	intra := testExtension(video.PictureTypeI, video.StructureFrame)
	inter := testExtension(video.PictureTypeP, video.StructureFrame)
	both := testExtension(video.PictureTypeB, video.StructureFrame)
	one := bit(1, 1)

	testcases := []struct {
		name       string
		codingType uint8
		extension  video.PictureCodingExtension
		// change adjusts the extension.
		change  func(e *video.PictureCodingExtension)
		mbWidth int
		data    []byte
		wantOK  bool
		// wantFirst and wantLast are the columns the slice has to cover.
		wantFirst int
		wantLast  int
	}{
		{
			name:       "intra coded row",
			codingType: video.PictureTypeI,
			extension:  intra,
			mbWidth:    testMBWidth,
			data:       intraSlice(3, testMBWidth, 8)[4:],
			wantOK:     true,
			wantLast:   testMBWidth - 1,
		},
		{
			name:       "zero stuffing behind the slice",
			codingType: video.PictureTypeI,
			extension:  intra,
			mbWidth:    testMBWidth,
			data:       append(intraSlice(3, testMBWidth, 8)[4:], make([]byte, 300)...),
			wantOK:     true,
			wantLast:   testMBWidth - 1,
		},
		{
			name:       "row with many escape coded coefficients",
			codingType: video.PictureTypeI,
			extension:  intra,
			mbWidth:    testMBWidth,
			data:       fatIntraSlice(3, testMBWidth, 8, 1)[4:],
			wantOK:     true,
			wantLast:   testMBWidth - 1,
		},
		{
			name:       "copy slice of a P picture",
			codingType: video.PictureTypeP,
			extension:  inter,
			mbWidth:    90,
			data:       video.AppendCopySlice(nil, video.CopySlice{Row: 1, MBWidth: 90, CodingType: video.PictureTypeP})[4:],
			wantOK:     true,
			wantLast:   89,
		},
		{
			name:       "copy slice that needs macroblock_escape",
			codingType: video.PictureTypeB,
			extension:  both,
			mbWidth:    200,
			data:       video.AppendCopySlice(nil, video.CopySlice{Row: 1, MBWidth: 200, CodingType: video.PictureTypeB, Backward: true})[4:],
			wantOK:     true,
			wantLast:   199,
		},
		{
			name:       "field copy slice of a P picture",
			codingType: video.PictureTypeP,
			extension:  inter,
			mbWidth:    90,
			data:       video.AppendCopySlice(nil, video.CopySlice{Row: 1, MBWidth: 90, CodingType: video.PictureTypeP, Field: 2})[4:],
			wantOK:     true,
			wantLast:   89,
		},
		{
			name:       "field copy slice of a B picture",
			codingType: video.PictureTypeB,
			extension:  both,
			mbWidth:    90,
			data:       video.AppendCopySlice(nil, video.CopySlice{Row: 1, MBWidth: 90, CodingType: video.PictureTypeB, Backward: true, Field: 1})[4:],
			wantOK:     true,
			wantLast:   89,
		},
		{
			name:       "copy slice with frame_pred_frame_dct",
			codingType: video.PictureTypeP,
			extension:  inter,
			change: func(e *video.PictureCodingExtension) {
				e.FramePredFrameDCT = true
			},
			mbWidth:  90,
			data:     video.AppendCopySlice(nil, video.CopySlice{Row: 1, MBWidth: 90, CodingType: video.PictureTypeP, FramePredFrameDCT: true})[4:],
			wantOK:   true,
			wantLast: 89,
		},
		{
			name:       "slice of the second half of a row",
			codingType: video.PictureTypeP,
			extension:  inter,
			mbWidth:    testMBWidth,
			data:       partialSlice(1, 3, 5, 8)[4:],
			wantOK:     true,
			wantFirst:  3,
			wantLast:   5,
		},
		{
			name:       "intra_slice_flag with extra information",
			codingType: video.PictureTypeI,
			extension:  intra,
			mbWidth:    1,
			data: video.WriteBits(nil, append([]video.BitField{
				bit(8, 5), one, bit(0x80, 8), one, bit(0xAB, 8), bit(0, 1),
			}, emptyIntra(one)...)...),
			wantOK: true,
		},
		{
			name:       "coded macroblocks of a P picture",
			codingType: video.PictureTypeP,
			extension:  inter,
			mbWidth:    4,
			data: sliceData(
				// MC, coded: frame prediction, a vector with residuals,
				// pattern 32 (first block), first coefficient 1s, EOB.
				one, bit(1, 1), bit(2, 2), bit(0, 1), bit(2, 3), bit(3, 2), bit(3, 3), bit(1, 1),
				bit(0xB, 4), bit(2, 2), bit(2, 2),
				// No MC, coded, with quantiser: pattern 60 (all luminance),
				// an escape as first coefficient, then 0/1 and EOB.
				one, bit(1, 5), bit(0, 1), bit(9, 5), bit(7, 3),
				bit(1, 6), bit(5, 6), bit(100, 12), bit(6, 3), bit(2, 2),
				bit(2, 2), bit(2, 2), bit(2, 2), bit(2, 2), bit(2, 2), bit(2, 2),
				// Intra with quantiser.
				one, bit(1, 6), bit(0, 1), bit(9, 5),
				bit(5, 3), bit(5, 3), bit(2, 2), bit(4, 3), bit(2, 2), bit(4, 3), bit(2, 2), bit(4, 3), bit(2, 2),
				bit(1, 2), bit(1, 1), bit(2, 2), bit(0, 2), bit(2, 2),
				// Dual prime.
				one, bit(1, 3), bit(3, 2), one, bit(2, 2), one, bit(0, 1),
			),
			wantOK:   true,
			wantLast: 3,
		},
		{
			name:       "macroblocks of a B picture",
			codingType: video.PictureTypeB,
			extension:  both,
			mbWidth:    3,
			data: sliceData(
				// Interpolated, not coded, field prediction.
				one, bit(2, 2), bit(1, 2),
				one, one, one, bit(0, 1), one, one,
				one, one, one, bit(0, 1), one, one,
				// Backward, coded, with a vector of magnitude 16.
				one, bit(3, 3), bit(2, 2), bit(0, 1), bit(0x19, 11), bit(1, 2), one,
				bit(0xB, 4), bit(2, 2), bit(2, 2),
				// Forward, coded, with quantiser.
				one, bit(3, 6), bit(2, 2), bit(1, 1), bit(7, 5), one, one,
				bit(0xB, 4), bit(0, 1), bit(3, 2), bit(1, 1), bit(2, 2),
			),
			wantOK:   true,
			wantLast: 2,
		},
		{
			name:       "concealment motion vectors and the other coefficient table",
			codingType: video.PictureTypeI,
			extension:  intra,
			change: func(e *video.PictureCodingExtension) {
				e.ConcealmentMotionVectors = true
				e.IntraVLCFormat = true
				e.FCode[0] = [2]uint8{2, 2}
			},
			mbWidth: 1,
			data: sliceData(append([]video.BitField{
				one, bit(1, 1), bit(0, 1),
				// motion_vectors(0): magnitude 1 with one residual bit each.
				bit(2, 3), bit(1, 1), bit(3, 3), bit(0, 1),
				one, // marker_bit
			},
				// Six blocks: DC size 0, the coefficient 0/1 (10 and a
				// sign), End of Block (0110).
				slices.Concat(
					repeatFields(4, bit(4, 3), bit(2, 2), bit(0, 1), bit(6, 4)),
					repeatFields(2, bit(0, 2), bit(2, 2), bit(1, 1), bit(6, 4)),
				)...)...),
			wantOK: true,
		},
		{
			name:       "no data",
			codingType: video.PictureTypeI,
			extension:  intra,
			mbWidth:    testMBWidth,
			data:       []byte{},
		},
		{
			name:       "nothing but zeros",
			codingType: video.PictureTypeI,
			extension:  intra,
			mbWidth:    testMBWidth,
			data:       make([]byte, 100),
		},
		{
			name:       "quantiser_scale_code 0",
			codingType: video.PictureTypeI,
			extension:  intra,
			mbWidth:    1,
			data:       video.WriteBits(nil, append([]video.BitField{bit(0, 5), bit(0, 1)}, emptyIntra(one)...)...),
		},
		{
			name:       "slice that was cut off",
			codingType: video.PictureTypeI,
			extension:  intra,
			mbWidth:    testMBWidth,
			data:       append(slices.Clone(fatIntraSlice(3, testMBWidth, 8, 1)[4:2000]), make([]byte, 50)...),
		},
		{
			name:       "slice that lost 16 packets from its middle",
			codingType: video.PictureTypeI,
			extension:  intra,
			mbWidth:    testMBWidth,
			data: func() (data []byte) {
				full := fatIntraSlice(3, testMBWidth, 8, 1)[4:]
				data = append(slices.Clone(full[:180]), full[180+16*payloadSize:]...)
				return
			}(),
		},
		{
			name:       "more macroblocks than the row has",
			codingType: video.PictureTypeI,
			extension:  intra,
			mbWidth:    testMBWidth,
			data:       intraSlice(3, testMBWidth+1, 8)[4:],
		},
		{
			name:       "skipped macroblock in an I picture",
			codingType: video.PictureTypeI,
			extension:  intra,
			mbWidth:    testMBWidth,
			data:       sliceData(append(emptyIntra(one), emptyIntra(bit(3, 3))...)...),
		},
		{
			name:       "bits that are no macroblock_address_increment",
			codingType: video.PictureTypeI,
			extension:  intra,
			mbWidth:    testMBWidth,
			data:       sliceData(bit(0xF, 11), bit(0xFFFF, 16)),
		},
		{
			name:       "bits that are no macroblock_type",
			codingType: video.PictureTypeP,
			extension:  inter,
			mbWidth:    testMBWidth,
			data:       sliceData(one, bit(0, 6), bit(0xFFFF, 16)),
		},
		{
			name:       "reserved frame_motion_type",
			codingType: video.PictureTypeP,
			extension:  inter,
			mbWidth:    testMBWidth,
			data:       sliceData(one, bit(1, 3), bit(0, 2), one, one),
		},
		{
			name:       "quantiser_scale_code 0 in a macroblock",
			codingType: video.PictureTypeI,
			extension:  intra,
			mbWidth:    1,
			data:       sliceData(append([]video.BitField{one, bit(1, 2), bit(0, 1), bit(0, 5)}, emptyIntra(one)[3:]...)...),
		},
		{
			name:       "bits that are no motion_code",
			codingType: video.PictureTypeP,
			extension:  inter,
			mbWidth:    testMBWidth,
			data:       sliceData(one, bit(1, 3), bit(2, 2), bit(1, 11), one, bit(0xFF, 8)),
		},
		{
			name:       "vector with an f_code that cannot code it",
			codingType: video.PictureTypeP,
			extension:  inter,
			change: func(e *video.PictureCodingExtension) {
				e.FCode[0] = [2]uint8{15, 15}
			},
			mbWidth: testMBWidth,
			data:    sliceData(one, bit(1, 3), bit(2, 2), bit(2, 3), one, bit(0xFF, 8)),
		},
		{
			name:       "backward vector with bits that are no motion_code",
			codingType: video.PictureTypeB,
			extension:  both,
			mbWidth:    testMBWidth,
			data:       sliceData(one, bit(2, 3), bit(2, 2), bit(1, 11), one, bit(0xFF, 8)),
		},
		{
			name:       "missing marker bit behind concealment motion vectors",
			codingType: video.PictureTypeI,
			extension:  intra,
			change: func(e *video.PictureCodingExtension) {
				e.ConcealmentMotionVectors = true
			},
			mbWidth: 1,
			data:    sliceData(append([]video.BitField{one, bit(1, 1), bit(0, 1), one, one, bit(0, 1)}, emptyIntra(one)[3:]...)...),
		},
		{
			name:       "bits that are no coded_block_pattern",
			codingType: video.PictureTypeP,
			extension:  inter,
			mbWidth:    testMBWidth,
			data:       sliceData(one, bit(1, 2), bit(0, 1), bit(0, 9), bit(0xFF, 8)),
		},
		{
			name:       "coded_block_pattern 0",
			codingType: video.PictureTypeP,
			extension:  inter,
			mbWidth:    testMBWidth,
			data:       sliceData(one, bit(1, 2), bit(0, 1), bit(1, 9), bit(0xFF, 8)),
		},
		{
			name:       "bits that are no dct_dc_size",
			codingType: video.PictureTypeI,
			extension:  intra,
			mbWidth:    1,
			data: sliceData(append([]video.BitField{one, bit(1, 1), bit(0, 1)},
				slices.Concat(repeatFields(4, bit(4, 3), bit(2, 2)), []video.BitField{bit(0x3FF, 10), bit(0x7FF, 11), bit(0, 12)})...)...),
		},
		{
			name:       "bits that are no coefficient",
			codingType: video.PictureTypeI,
			extension:  intra,
			mbWidth:    1,
			data:       sliceData(one, bit(1, 1), bit(0, 1), bit(4, 3), bit(0, 16), bit(0xFF, 8)),
		},
		{
			name:       "bits that are no first coefficient",
			codingType: video.PictureTypeP,
			extension:  inter,
			mbWidth:    testMBWidth,
			data:       sliceData(one, bit(1, 2), bit(0, 1), bit(0xB, 4), bit(0, 16), bit(0xFF, 8)),
		},
		{
			name:       "block with more than 64 coefficients",
			codingType: video.PictureTypeI,
			extension:  intra,
			mbWidth:    1,
			data: sliceData(append(append([]video.BitField{one, bit(1, 1), bit(0, 1), bit(4, 3)},
				repeatFields(64, bit(6, 3))...), emptyIntra(one)[4:]...)...),
		},
		{
			name:       "slice that ends in the middle of a macroblock",
			codingType: video.PictureTypeI,
			extension:  intra,
			mbWidth:    1,
			data:       sliceData(one, bit(1, 1), bit(0, 1), bit(4, 3), bit(1, 6)),
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			extension := tc.extension
			if tc.change != nil {
				tc.change(&extension)
			}
			first, last, ok := video.CheckSlice(tc.codingType, extension, tc.mbWidth, tc.data)
			assert.Equal(t, tc.wantOK, ok)
			if tc.wantOK {
				assert.Equal(t, tc.wantFirst, first)
				assert.Equal(t, tc.wantLast, last)
			}
		})
	}
}
