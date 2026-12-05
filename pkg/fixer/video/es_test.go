package video_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
)

func TestScanElements(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name       string
		payload    []byte
		boundaries []int
		cleanEnd   bool
		want       []video.Element
	}{
		{
			name: "empty",
		},
		{
			name:    "no start code",
			payload: []byte{0x12, 0x00, 0x00, 0x02, 0x00},
		},
		{
			name:     "elements end at the next start code",
			payload:  []byte{0, 0, 1, 0x00, 0xAA, 0, 0, 1, 0xB5, 0xBB, 0xCC, 0, 0, 1, 0x01, 0xDD},
			cleanEnd: true,
			want: []video.Element{
				{Code: 0x00, Start: 0, End: 5, Terminated: true},
				{Code: 0xB5, Start: 5, End: 11, Terminated: true},
				{Code: 0x01, Start: 11, End: 16, Terminated: true},
			},
		},
		{
			name:    "last element is open without a clean end",
			payload: []byte{0, 0, 1, 0x01, 0xAA, 0, 0, 1, 0x02, 0xBB},
			want: []video.Element{
				{Code: 0x01, Start: 0, End: 5, Terminated: true},
				{Code: 0x02, Start: 5, End: 10},
			},
		},
		{
			name:     "zero stuffing belongs to the element in front",
			payload:  []byte{0xFF, 0, 0, 1, 0x01, 0xAA, 0, 0, 0, 0, 1, 0x02, 0xBB},
			cleanEnd: true,
			want: []video.Element{
				{Code: 0x01, Start: 1, End: 8, Terminated: true},
				{Code: 0x02, Start: 8, End: 13, Terminated: true},
			},
		},
		{
			name:       "a boundary ends the element in front of it",
			payload:    []byte{0, 0, 1, 0x01, 0xAA, 0xBB, 0xCC, 0, 0, 1, 0x03, 0xDD},
			boundaries: []int{6},
			cleanEnd:   true,
			want: []video.Element{
				{Code: 0x01, Start: 0, End: 6},
				{Code: 0x03, Start: 7, End: 12, Segment: 1, Terminated: true},
			},
		},
		{
			name:       "no start code is found across a boundary",
			payload:    []byte{0, 0, 1, 0x01, 0xAA, 0, 0, 1, 0x02, 0xBB},
			boundaries: []int{7},
			cleanEnd:   true,
			want: []video.Element{
				{Code: 0x01, Start: 0, End: 7},
			},
		},
		{
			name:       "the code byte must lie in the same run",
			payload:    []byte{0, 0, 1, 0x01, 0xAA, 0, 0, 1, 0x02, 0xBB},
			boundaries: []int{8},
			cleanEnd:   true,
			want: []video.Element{
				{Code: 0x01, Start: 0, End: 8},
			},
		},
		{
			name:       "a boundary at the end leaves the last element open",
			payload:    []byte{0, 0, 1, 0x01, 0xAA, 0, 0, 1, 0x02, 0xBB},
			boundaries: []int{10},
			cleanEnd:   true,
			want: []video.Element{
				{Code: 0x01, Start: 0, End: 5, Terminated: true},
				{Code: 0x02, Start: 5, End: 10},
			},
		},
		{
			name:       "boundaries at the start, repeated and out of range",
			payload:    []byte{0, 0, 1, 0x01, 0xAA, 0, 0, 1, 0x02, 0xBB},
			boundaries: []int{0, 5, 5, 99},
			cleanEnd:   true,
			want: []video.Element{
				{Code: 0x01, Start: 0, End: 5, Segment: 1},
				{Code: 0x02, Start: 5, End: 10, Segment: 3, Terminated: true},
			},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := video.ScanElements(tc.payload, tc.boundaries, tc.cleanEnd)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParseSequence(t *testing.T) {
	t.Parallel()

	// extension builds the data of a sequence_extension.
	extension := func(progressive uint32, horizontal uint32, vertical uint32, n uint32, d uint32) (data []byte) {
		data = video.WriteBits(nil, bit(1, 4), bit(0x44, 8), bit(progressive, 1), bit(1, 2), bit(horizontal, 2), bit(vertical, 2),
			bit(0, 12), bit(1, 1), bit(0, 8), bit(0, 1), bit(n, 2), bit(d, 5))
		return
	}
	// header builds the data of a sequence_header.
	header := func(width uint32, height uint32, rate uint32, marker uint32, intra uint32, nonIntra uint32) (data []byte) {
		fields := []video.BitField{bit(width, 12), bit(height, 12), bit(3, 4), bit(rate, 4), bit(0x3FFFF, 18), bit(marker, 1), bit(112, 10), bit(0, 1), bit(intra, 1)}
		if intra == 1 {
			for range 64 {
				fields = append(fields, bit(16, 8))
			}
		}
		fields = append(fields, bit(nonIntra, 1))
		if nonIntra == 1 {
			for range 64 {
				fields = append(fields, bit(16, 8))
			}
		}
		data = video.WriteBits(nil, fields...)
		return
	}

	testcases := []struct {
		name      string
		header    []byte
		extension []byte
		want      video.Sequence
		wantSize  int
		wantOK    bool
	}{
		{
			name:      "1440x1080 interlaced at 29.97 Hz",
			header:    header(1440, 1080, 4, 1, 0, 0),
			extension: extension(0, 0, 0, 0, 0),
			want:      video.Sequence{Width: 1440, Height: 1080, MBWidth: 90, MBHeight: 68, FramePeriod: 3003, Addressable: true},
			wantSize:  8,
			wantOK:    true,
		},
		{
			name:      "1920x1080 interlaced with both matrices",
			header:    header(1920, 1080, 4, 1, 1, 1),
			extension: extension(0, 0, 0, 0, 0),
			want:      video.Sequence{Width: 1920, Height: 1080, MBWidth: 120, MBHeight: 68, FramePeriod: 3003, Addressable: true},
			wantSize:  136,
			wantOK:    true,
		},
		{
			name:      "one matrix",
			header:    header(720, 480, 4, 1, 0, 1),
			extension: extension(0, 0, 0, 0, 0),
			want:      video.Sequence{Width: 720, Height: 480, MBWidth: 45, MBHeight: 30, FramePeriod: 3003, Addressable: true},
			wantSize:  72,
			wantOK:    true,
		},
		{
			name:      "1280x720 progressive at 59.94 Hz",
			header:    header(1280, 720, 7, 1, 0, 0),
			extension: extension(1, 0, 0, 0, 0),
			want:      video.Sequence{Width: 1280, Height: 720, MBWidth: 80, MBHeight: 45, Progressive: true, FramePeriod: 1502, Addressable: true},
			wantSize:  8,
			wantOK:    true,
		},
		{
			name:      "25 Hz and odd sizes round up",
			header:    header(721, 577, 3, 1, 0, 0),
			extension: extension(0, 0, 0, 0, 0),
			want:      video.Sequence{Width: 721, Height: 577, MBWidth: 46, MBHeight: 38, FramePeriod: 3600, Addressable: true},
			wantSize:  8,
			wantOK:    true,
		},
		{
			name:      "frame rate extension",
			header:    header(1440, 1080, 5, 1, 0, 0),
			extension: extension(0, 0, 0, 1, 2),
			want:      video.Sequence{Width: 1440, Height: 1080, MBWidth: 90, MBHeight: 68, FramePeriod: 4500, Addressable: true},
			wantSize:  8,
			wantOK:    true,
		},
		{
			name:      "size extensions make the picture too high for plain slice start codes",
			header:    header(3840, 0x0F0, 4, 1, 0, 0),
			extension: extension(1, 0, 1, 0, 0),
			want:      video.Sequence{Width: 3840, Height: 4336, MBWidth: 240, MBHeight: 271, Progressive: true, FramePeriod: 3003},
			wantSize:  8,
			wantOK:    true,
		},
		{
			name:      "unknown frame rate has no period",
			header:    header(1440, 1080, 15, 1, 0, 0),
			extension: extension(0, 0, 0, 0, 0),
			want:      video.Sequence{Width: 1440, Height: 1080, MBWidth: 90, MBHeight: 68, Addressable: true},
			wantSize:  8,
			wantOK:    true,
		},
		{
			name:      "missing marker bit",
			header:    header(1440, 1080, 4, 0, 0, 0),
			extension: extension(0, 0, 0, 0, 0),
			wantSize:  8,
		},
		{
			name:      "zero size",
			header:    header(0, 1080, 4, 1, 0, 0),
			extension: extension(0, 0, 0, 0, 0),
			wantSize:  8,
		},
		{
			name:      "truncated header",
			header:    header(1440, 1080, 4, 1, 1, 0)[:40],
			extension: extension(0, 0, 0, 0, 0),
			wantSize:  72,
		},
		{
			name:      "truncated extension",
			header:    header(1440, 1080, 4, 1, 0, 0),
			extension: extension(0, 0, 0, 0, 0)[:5],
			wantSize:  8,
		},
		{
			name:      "extension of another kind",
			header:    header(1440, 1080, 4, 1, 0, 0),
			extension: video.AppendPictureCodingExtension(nil, video.PictureCodingExtension{PictureStructure: 3})[4:],
			wantSize:  8,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, size, ok := video.ParseSequence(tc.header, tc.extension)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantSize, size)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParseGroupHeader(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name       string
		data       []byte
		wantCode   uint32
		wantClosed bool
		wantBroken bool
		wantOK     bool
	}{
		{
			name:     "open group",
			data:     []byte{0x12, 0x34, 0x56, 0x00},
			wantCode: 0x12345600 >> 7,
			wantOK:   true,
		},
		{
			name:       "closed group",
			data:       []byte{0x00, 0x00, 0x00, 0x40},
			wantClosed: true,
			wantOK:     true,
		},
		{
			name:       "broken link",
			data:       []byte{0x00, 0x00, 0x00, 0x20},
			wantBroken: true,
			wantOK:     true,
		},
		{
			name:     "too short",
			data:     []byte{0xFF, 0xFF, 0xFF},
			wantCode: 0x1FFFFFE,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			code, closed, broken, ok := video.ParseGroupHeader(tc.data)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantCode, code)
			assert.Equal(t, tc.wantClosed, closed)
			assert.Equal(t, tc.wantBroken, broken)
		})
	}
}

func TestPictureHeader(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name     string
		header   video.PictureHeader
		want     []byte
		wantSize int
	}{
		{
			name:     "I picture",
			header:   video.PictureHeader{TemporalReference: 2, CodingType: video.PictureTypeI, VBVDelay: 0xFFFF},
			want:     []byte{0, 0, 1, 0x00, 0x00, 0x8F, 0xFF, 0xF8},
			wantSize: 4,
		},
		{
			name:     "P picture",
			header:   video.PictureHeader{TemporalReference: 1023, CodingType: video.PictureTypeP, VBVDelay: 0x1234},
			want:     []byte{0, 0, 1, 0x00, 0xFF, 0xD0, 0x91, 0xA3, 0x80},
			wantSize: 5,
		},
		{
			name:     "B picture",
			header:   video.PictureHeader{TemporalReference: 5, CodingType: video.PictureTypeB, VBVDelay: 0},
			want:     []byte{0, 0, 1, 0x00, 0x01, 0x58, 0x00, 0x03, 0xB8},
			wantSize: 5,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := video.AppendPictureHeader([]byte{0xEE}, tc.header)
			assert.Equal(t, append([]byte{0xEE}, tc.want...), got)

			parsed, size, ok := video.ParsePictureHeader(tc.want[4:])
			assert.True(t, ok)
			assert.Equal(t, tc.wantSize, size)
			assert.Equal(t, tc.header, parsed)
		})
	}
}

func TestParsePictureHeader_Invalid(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name     string
		data     []byte
		wantSize int
	}{
		{
			name:     "empty",
			data:     nil,
			wantSize: 4,
		},
		{
			name:     "forbidden coding type 0",
			data:     []byte{0x00, 0x07, 0xFF, 0xF8},
			wantSize: 4,
		},
		{
			name:     "D picture",
			data:     []byte{0x00, 0x27, 0xFF, 0xF8},
			wantSize: 4,
		},
		{
			name:     "truncated P picture",
			data:     []byte{0x00, 0x97, 0xFF, 0xF8},
			wantSize: 5,
		},
		{
			name:     "extra information runs past the end",
			data:     []byte{0x00, 0x8F, 0xFF, 0xFF, 0xFF},
			wantSize: 6,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, size, ok := video.ParsePictureHeader(tc.data)
			assert.False(t, ok)
			assert.Equal(t, tc.wantSize, size)
		})
	}
}

func TestParsePictureHeader_ExtraInformation(t *testing.T) {
	t.Parallel()

	// extra_bit_picture set once, one byte of extra information, then the end.
	data := video.WriteBits(nil, bit(7, 10), bit(1, 3), bit(0xFFFF, 16), bit(1, 1), bit(0xAB, 8), bit(0, 1))
	header, size, ok := video.ParsePictureHeader(data)
	assert.True(t, ok)
	assert.Equal(t, 5, size)
	assert.Equal(t, video.PictureHeader{TemporalReference: 7, CodingType: video.PictureTypeI, VBVDelay: 0xFFFF}, header)
}

func TestPictureCodingExtension(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name      string
		extension video.PictureCodingExtension
		want      []byte
	}{
		{
			name: "broadcast I picture",
			extension: video.PictureCodingExtension{
				FCode:            [2][2]uint8{{15, 15}, {15, 15}},
				IntraDCPrecision: 2,
				PictureStructure: video.StructureFrame,
				TopFieldFirst:    true,
				QScaleType:       true,
				IntraVLCFormat:   true,
			},
			want: []byte{0, 0, 1, 0xB5, 0x8F, 0xFF, 0xFB, 0x98, 0x00},
		},
		{
			name: "every flag set",
			extension: video.PictureCodingExtension{
				FCode:                    [2][2]uint8{{1, 2}, {3, 4}},
				IntraDCPrecision:         3,
				PictureStructure:         video.StructureBottom,
				TopFieldFirst:            true,
				FramePredFrameDCT:        true,
				ConcealmentMotionVectors: true,
				QScaleType:               true,
				IntraVLCFormat:           true,
				AlternateScan:            true,
				RepeatFirstField:         true,
				Chroma420Type:            true,
				ProgressiveFrame:         true,
			},
			want: []byte{0, 0, 1, 0xB5, 0x81, 0x23, 0x4E, 0xFF, 0x80},
		},
		{
			name: "no flag set",
			extension: video.PictureCodingExtension{
				FCode:            [2][2]uint8{{9, 9}, {9, 9}},
				PictureStructure: video.StructureTop,
			},
			want: []byte{0, 0, 1, 0xB5, 0x89, 0x99, 0x91, 0x00, 0x00},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := video.AppendPictureCodingExtension(nil, tc.extension)
			assert.Equal(t, tc.want, got)

			parsed, size, ok := video.ParsePictureCodingExtension(got[4:])
			assert.True(t, ok)
			assert.Equal(t, 5, size)
			assert.Equal(t, tc.extension, parsed)
		})
	}
}

func TestParsePictureCodingExtension_Special(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name          string
		data          []byte
		wantSize      int
		wantOK        bool
		wantComposite bool
	}{
		{
			name:          "composite display fields are skipped",
			data:          []byte{0x8F, 0xFF, 0xF3, 0x00, 0x7F, 0xFF, 0xFF, 0xC0},
			wantSize:      7,
			wantOK:        true,
			wantComposite: true,
		},
		{
			name:          "composite display fields are missing",
			data:          []byte{0x8F, 0xFF, 0xF3, 0x00, 0x40},
			wantSize:      7,
			wantComposite: true,
		},
		{
			name:     "another extension",
			data:     []byte{0x1F, 0xFF, 0xF3, 0x00, 0x00},
			wantSize: 5,
		},
		{
			name:     "reserved picture structure",
			data:     []byte{0x8F, 0xFF, 0xF0, 0x00, 0x00},
			wantSize: 5,
		},
		{
			name:     "too short",
			data:     []byte{0x8F, 0xFF, 0xF3},
			wantSize: 5,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			extension, size, ok := video.ParsePictureCodingExtension(tc.data)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantSize, size)
			assert.Equal(t, tc.wantComposite, extension.CompositeDisplay)
		})
	}
}

func TestAssess_SliceStart(t *testing.T) {
	t.Parallel()

	// rows lists each row twice: two slices of half a row each.
	var rows []int
	for row := 1; row <= testMBHeight; row++ {
		rows = append(rows, row, row)
	}

	testcases := []struct {
		name string
		// first and last delimit the slices that are lost, counted from 1.
		first       int
		last        int
		wantMissing []int
	}{
		{
			// The slice in front of the loss is the second of row 2. It
			// ends with the last macroblock of the row, so it is complete.
			name:        "loss ends in front of the first slice of a row",
			first:       5,
			last:        6,
			wantMissing: []int{3},
		},
		{
			// The slice in front of the loss is the first of row 3; the
			// second slice of row 4 survives but does not begin its row.
			name:        "loss ends in front of the second slice of a row",
			first:       6,
			last:        7,
			wantMissing: []int{3, 4},
		},
		{
			name:        "16 packets without a gap",
			first:       6,
			last:        13,
			wantMissing: []int{3, 4, 5, 6, 7},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := buildStream(respecOne(9, func(spec *frameSpec) {
				spec.rowList = rows
			}), 2)
			got := video.Assess(videoUnits(t, s.dropRows(9, tc.first, tc.last)))[9]
			if !assert.Len(t, got.Pictures, 1) {
				return
			}
			assert.True(t, got.Damaged)
			assert.False(t, got.Orphans)
			assert.Equal(t, rowFlags(tc.wantMissing...), got.Pictures[0].Rows)
		})
	}
}

func TestSliceStartsRow(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name string
		data []byte
		want bool
	}{
		{
			name: "first macroblock of the row",
			data: video.WriteBits(nil, bit(10, 5), bit(0, 1), bit(1, 1), bit(1, 3)),
			want: true,
		},
		{
			name: "fourth macroblock of the row",
			data: video.WriteBits(nil, bit(10, 5), bit(0, 1), bit(3, 4), bit(1, 3)),
		},
		{
			name: "behind an escape",
			data: video.WriteBits(nil, bit(10, 5), bit(0, 1), bit(8, 11), bit(1, 1)),
		},
		{
			name: "intra_slice_flag and extra information in front",
			data: video.WriteBits(nil, bit(10, 5), bit(1, 1), bit(1, 1), bit(0x7F, 7), bit(1, 1), bit(0xAB, 8), bit(0, 1), bit(1, 1)),
			want: true,
		},
		{
			name: "intra_slice_flag in front of a later macroblock",
			data: video.WriteBits(nil, bit(10, 5), bit(1, 1), bit(1, 1), bit(0x7F, 7), bit(0, 1), bit(3, 3)),
		},
		{
			name: "extra information without an end",
			data: []byte{0xFF, 0xFF, 0xFF},
		},
		{
			name: "empty",
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, video.SliceStartsRow(tc.data))
		})
	}
}
