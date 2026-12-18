package video_test

import (
	"bytes"
	"io"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

const (
	testPMTPID   uint16 = 0x1F0
	testPCRPID   uint16 = 0x1FF
	testVideoPID uint16 = 0x100
	testAudioPID uint16 = 0x110
	// testFramePeriod is the frame period of the synthetic streams (29.97 Hz).
	testFramePeriod = 3003
	// testWidth and testHeight make 6 macroblocks in each of 16 rows.
	testWidth    = 96
	testHeight   = 256
	testMBWidth  = 6
	testMBHeight = 16
)

// bit is a shorthand for a video.BitField.
func bit(value uint32, size uint) (field video.BitField) {
	field = video.BitField{Value: value, Size: size}
	return
}

// sequenceHeaders returns a sequence_header for the given size at 29.97 Hz,
// followed by an interlaced sequence_extension unless legacy is set.
func sequenceHeaders(width int, height int, legacy bool) (es []byte) {
	es = video.WriteBits([]byte{0, 0, 1, video.CodeSequence},
		bit(uint32(width), 12), bit(uint32(height), 12),
		bit(3, 4),        // aspect_ratio_information 16:9
		bit(4, 4),        // frame_rate_code 29.97
		bit(0x3FFFF, 18), // bit_rate_value
		bit(1, 1),        // marker_bit
		bit(112, 10),     // vbv_buffer_size_value
		bit(0, 1),        // constrained_parameters_flag
		bit(0, 1),        // load_intra_quantiser_matrix
		bit(0, 1),        // load_non_intra_quantiser_matrix
	)
	if legacy {
		return
	}
	es = video.WriteBits(append(es, 0, 0, 1, video.CodeExtension),
		bit(1, 4),    // sequence_extension
		bit(0x44, 8), // profile_and_level_indication MP@HL
		bit(0, 1),    // progressive_sequence
		bit(1, 2),    // chroma_format 4:2:0
		bit(0, 2), bit(0, 2),
		bit(0, 12), // bit_rate_extension
		bit(1, 1),  // marker_bit
		bit(0, 8),  // vbv_buffer_size_extension
		bit(0, 1),  // low_delay
		bit(0, 2), bit(0, 5),
	)
	return
}

// groupHeader returns a group_of_pictures_header, open unless closed is set.
func groupHeader(closed bool) (es []byte) {
	flag := uint32(0)
	if closed {
		flag = 1
	}
	es = video.WriteBits([]byte{0, 0, 1, video.CodeGroup}, bit(0, 25), bit(flag, 1), bit(0, 1))
	return
}

// testExtension returns the picture_coding_extension of the synthetic
// streams, which is the one the measured broadcasts use.
func testExtension(codingType uint8, structure uint8) (extension video.PictureCodingExtension) {
	extension = video.PictureCodingExtension{
		FCode:            [2][2]uint8{{15, 15}, {15, 15}},
		PictureStructure: structure,
		TopFieldFirst:    true,
		Chroma420Type:    false,
	}
	if codingType != video.PictureTypeI {
		extension.FCode[0] = [2]uint8{3, 2}
	}
	if codingType == video.PictureTypeB {
		extension.FCode[1] = [2]uint8{3, 2}
	}
	return
}

// intraSlice returns a slice of an I picture whose macroblocks are all intra
// coded without any coefficient, which decodes to a flat grey row.
func intraSlice(row int, mbWidth int, quantiser uint8) (es []byte) {
	fields := []video.BitField{bit(uint32(quantiser), 5), bit(0, 1)}
	for range mbWidth {
		fields = append(fields,
			bit(1, 1), // macroblock_address_increment 1
			bit(1, 1), // macroblock_type intra
			bit(0, 1), // dct_type frame
		)
		for range 4 {
			fields = append(fields, bit(4, 3), bit(2, 2)) // dct_dc_size_luminance 0, end of block
		}
		for range 2 {
			fields = append(fields, bit(0, 2), bit(2, 2)) // dct_dc_size_chrominance 0, end of block
		}
	}
	es = video.WriteBits([]byte{0, 0, 1, byte(row)}, fields...)
	return
}

// fatIntraSlice returns a slice of an I picture whose macroblocks are all
// intra coded with 31 escape coded coefficients in every block, which makes
// a row of testMBWidth macroblocks a little more than 18 transport packets
// long. seed varies the levels.
func fatIntraSlice(row int, mbWidth int, quantiser uint8, seed int) (es []byte) {
	fields := []video.BitField{bit(uint32(quantiser), 5), bit(0, 1)}
	level := uint32(seed*31 + row)
	for range mbWidth {
		fields = append(fields, bit(1, 1), bit(1, 1), bit(0, 1))
		for block := range 6 {
			if block < 4 {
				fields = append(fields, bit(4, 3)) // dct_dc_size_luminance 0
			} else {
				fields = append(fields, bit(0, 2)) // dct_dc_size_chrominance 0
			}
			for range 31 {
				level = level*1103515245 + 12345
				// Escape, run 1, a level from 1 to 1024.
				fields = append(fields, bit(1, 6), bit(1, 6), bit(level>>16&0x3FF+1, 12))
			}
			fields = append(fields, bit(2, 2)) // End of Block
		}
	}
	es = video.WriteBits([]byte{0, 0, 1, byte(row)}, fields...)
	return
}

// partialSlice returns a slice of a P picture that covers the macroblocks
// from column first to column last of a row with zero vector predictions.
func partialSlice(row int, first int, last int, quantiser uint8) (es []byte) {
	fields := []video.BitField{bit(uint32(quantiser), 5), bit(0, 1)}
	for _, increment := range []int{first + 1, last - first} {
		bits, size := video.AddressIncrement(increment)
		fields = append(fields,
			bit(bits, size),
			bit(1, 3), // macroblock_type: MC, not coded
			bit(2, 2), // frame_motion_type: frame
			bit(1, 1), bit(1, 1),
		)
	}
	es = video.WriteBits([]byte{0, 0, 1, byte(row)}, fields...)
	return
}

// frameSpec describes one coded picture of a synthetic stream.
type frameSpec struct {
	codingType        uint8
	temporalReference int
	// structure is the picture_structure; zero means a frame picture.
	structure uint8
	// rows is the number of slice rows; zero means testMBHeight.
	rows int
	// noHeaders leaves out the sequence and group headers of an I picture.
	noHeaders bool
	// legacy writes MPEG-1 style headers: no extensions at all.
	legacy bool
	// rowList, if not nil, lists the row of every slice in the order they
	// are written, instead of one slice for each of rows.
	rowList []int
	// height overrides testHeight in the sequence header of an I picture.
	height int
	// junk puts a byte that does not belong there behind the picture header.
	junk bool
	// prefix is written in front of the picture and suffix behind it.
	prefix []byte
	suffix []byte
	// closed sets closed_gop in the group header of an I picture.
	closed bool
	// shift moves the time stamps of the picture by that many frame periods.
	shift int
	// untimed leaves the time stamps out of the PES header.
	untimed bool
	// fat gives the slices of an I picture so many coefficients that each
	// is longer than 18 transport packets (see fatIntraSlice).
	fat bool
	// short is a row whose slice ends after half of its macroblocks, or 0.
	short int
	// chroma422 announces the 4:2:2 format in the sequence header of an I
	// picture. The slices stay what they are.
	chroma422 bool
	// slice, if not nil, returns the slice of a row, start code included,
	// instead of the usual one.
	slice func(row int, quantiser uint8) (es []byte)
	// extend, if not nil, changes the picture_coding_extension.
	extend func(e *video.PictureCodingExtension)
	// spill puts user data behind the sequence headers of an I picture that
	// fills the first transport packet and runs that many bytes into the
	// second one, like a sequence_header with quantiser matrices does it.
	// The group_of_pictures_header and the picture_header follow in the
	// second packet, and the slices are not aligned with the packets.
	spill int
	// tight leaves out the zero stuffing behind the slices, so that every
	// slice ends where the next start code begins, as in broadcast streams.
	// The slices are not aligned with the packets then.
	tight bool
}

// payloadSize is the number of payload bytes of a transport packet without
// an adaptation field.
const payloadSize = ts.PacketSize - 4

// codedPicture returns the elementary stream of the picture described by
// spec. seed makes the slices of different pictures differ. The stream is
// laid out for a simple packet arithmetic: zero stuffing in front of the
// first slice fills the transport packet that carries the PES header of
// pesHeaderSize bytes, and zero stuffing behind every slice makes it span
// exactly packetsPerSlice packets. Row r therefore lives in the packets
// 1+(r-1)*packetsPerSlice to r*packetsPerSlice of its PES packet, counting
// from 0.
func codedPicture(spec frameSpec, seed int, packetsPerSlice int, pesHeaderSize int) (es []byte) {
	structure := spec.structure
	if structure == 0 {
		structure = video.StructureFrame
	}
	rows := spec.rows
	if rows == 0 {
		rows = testMBHeight
	}
	rowList := spec.rowList
	if rowList == nil {
		rowList = rowRange(1, rows)
	}
	height := spec.height
	if height == 0 {
		height = testHeight
	}
	es = append(es, spec.prefix...)
	if spec.codingType == video.PictureTypeI && !spec.noHeaders {
		headers := sequenceHeaders(testWidth, height, spec.legacy)
		if spec.chroma422 {
			// chroma_format is 2 bits in the second byte of the
			// sequence_extension, which is the last start code.
			index := bytes.LastIndex(headers, []byte{0, 0, 1, video.CodeExtension}) + 5
			headers[index] = headers[index]&^0x06 | 0x04
		}
		es = append(es, headers...)
		if spec.spill > 0 {
			es = append(es, 0, 0, 1, video.CodeUserData)
			for len(es)+pesHeaderSize < payloadSize+spec.spill {
				es = append(es, 0x55)
			}
		}
		es = append(es, groupHeader(spec.closed)...)
	}
	es = video.AppendPictureHeader(es, video.PictureHeader{
		TemporalReference: spec.temporalReference,
		CodingType:        spec.codingType,
		VBVDelay:          0xFFFF,
	})
	if spec.junk {
		es = append(es, 0xAA)
	}
	if !spec.legacy {
		extension := testExtension(spec.codingType, structure)
		if spec.extend != nil {
			spec.extend(&extension)
		}
		es = video.AppendPictureCodingExtension(es, extension)
	}
	for len(es)+pesHeaderSize < payloadSize {
		es = append(es, 0)
	}
	for i, row := range rowList {
		start := len(es)
		quantiser := uint8((seed*7+row)%31 + 1)
		// A row that is listed twice in succession gets two slices of
		// half a row each.
		firstHalf := i+1 < len(rowList) && rowList[i+1] == row
		secondHalf := i > 0 && rowList[i-1] == row
		if spec.slice != nil {
			es = append(es, spec.slice(row, quantiser)...)
		} else if row == spec.short {
			es = append(es, partialSlice(row, 0, testMBWidth/2-1, quantiser)...)
		} else if spec.fat && spec.codingType == video.PictureTypeI {
			es = append(es, fatIntraSlice(row, testMBWidth, quantiser, seed)...)
		} else if firstHalf || secondHalf {
			column := 0
			if secondHalf {
				column = testMBWidth / 2
			}
			es = append(es, partialSlice(row, column, column+testMBWidth/2-1, quantiser)...)
		} else if spec.codingType == video.PictureTypeI {
			es = append(es, intraSlice(row, testMBWidth, quantiser)...)
		} else {
			es = video.AppendCopySlice(es, video.CopySlice{
				Row:                row,
				MBWidth:            testMBWidth,
				CodingType:         spec.codingType,
				Backward:           seed%2 == 1,
				QuantiserScaleCode: quantiser,
			})
		}
		for !spec.tight && len(es)-start < packetsPerSlice*payloadSize {
			es = append(es, 0)
		}
	}
	es = append(es, spec.suffix...)
	return
}

// gopPattern is the decode order of one group of pictures of the synthetic
// streams: I B B P B B, with the temporal references of an open GOP.
var gopPattern = []frameSpec{
	{codingType: video.PictureTypeI, temporalReference: 2},
	{codingType: video.PictureTypeB, temporalReference: 0},
	{codingType: video.PictureTypeB, temporalReference: 1},
	{codingType: video.PictureTypeP, temporalReference: 5},
	{codingType: video.PictureTypeB, temporalReference: 3},
	{codingType: video.PictureTypeB, temporalReference: 4},
}

// testStream is a synthetic transport stream with one video and one audio
// stream.
type testStream struct {
	data []byte
	// pictures holds the elementary stream of every picture in decode order.
	pictures [][]byte
	// specs holds the description of every picture.
	specs []frameSpec
	// first holds the index of the first transport packet of every picture.
	first []int
	// audio holds the index of the first packet of the audio PES packet
	// behind every picture.
	audio []int
	// times holds, for every picture, the number of frame periods its
	// decode time lies behind the one of the first picture of an unshifted
	// stream: its index plus its shift.
	times []int
	// packetsPerSlice is the number of transport packets of every slice.
	packetsPerSlice int
}

// videoHeader returns the PES header of picture number index in decode order.
func videoHeader(index int, codingType uint8) (header ts.PESHeader) {
	decode := ts.Timestamp(900000).Add(int64(index) * testFramePeriod)
	header = ts.PESHeader{StreamID: 0xE0, PTS: decode, DTS: ts.NoTimestamp, Unbounded: true, DataAlignment: true}
	if codingType != video.PictureTypeB {
		header.PTS = decode.Add(3 * testFramePeriod)
		header.DTS = decode
	}
	return
}

// buildStream multiplexes the pictures described by specs, each in a PES
// packet of its own, with a PCR packet in front and an audio PES packet
// behind every picture. See codedPicture for the packet layout.
func buildStream(specs []frameSpec, packetsPerSlice int) (s *testStream) {
	s = &testStream{specs: specs, packetsPerSlice: packetsPerSlice}
	b := tstest.NewBuilder()
	b.AddProgram(ts.Program{
		Number: 1,
		PMTPID: testPMTPID,
		PCRPID: testPCRPID,
		Streams: []ts.Stream{
			{PID: testVideoPID, Type: ts.StreamTypeMPEG2Video},
			{PID: testAudioPID, Type: ts.StreamTypeAACADTS},
		},
	})
	b.PSI()
	for i, spec := range specs {
		s.times = append(s.times, i+spec.shift)
		header := videoHeader(i+spec.shift, spec.codingType)
		if spec.untimed {
			header.PTS, header.DTS = ts.NoTimestamp, ts.NoTimestamp
		}
		raw, err := ts.AppendPESHeader(nil, header, 0)
		if err != nil {
			panic(err)
		}
		es := codedPicture(spec, i, packetsPerSlice, len(raw))
		s.pictures = append(s.pictures, es)
		b.PCR(testPCRPID, ts.PCR(int64(i)*testFramePeriod*300))
		first, _ := b.PES(testVideoPID, ts.PES{Header: header, Payload: es, RandomAccess: spec.codingType == video.PictureTypeI})
		s.first = append(s.first, first)
		audio := bytes.Repeat([]byte{byte(i), 0x55}, 150)
		first, _ = b.PES(testAudioPID, ts.PES{Header: ts.PESHeader{StreamID: 0xC0, PTS: ts.Timestamp(900000).Add(int64(i) * testFramePeriod)}, Payload: audio})
		s.audio = append(s.audio, first)
	}
	s.data = b.Bytes()
	return
}

// gops returns the specs of n groups of pictures.
func gops(n int) (specs []frameSpec) {
	for range n {
		specs = append(specs, gopPattern...)
	}
	return
}

// position returns the index in stream order of the picture with the given
// time (see testStream.times), or -1 if the stream has none.
func (s *testStream) position(time int) (index int) {
	index = slices.Index(s.times, time)
	return
}

// rowPackets returns the indices of the transport packets that carry the
// slices of the rows from first to last of picture number index.
func (s *testStream) rowPackets(index int, first int, last int) (packets []int) {
	for n := 1 + (first-1)*s.packetsPerSlice; n <= last*s.packetsPerSlice; n++ {
		packets = append(packets, s.first[index]+n)
	}
	return
}

// dropRows returns the stream without the packets that carry the rows from
// first to last of picture number index.
func (s *testStream) dropRows(index int, first int, last int) (data []byte) {
	data = tstest.Drop(s.data, s.rowPackets(index, first, last)...)
	return
}

// sliceOffset returns the offset of the slice of the given row within the
// elementary stream of a picture.
func sliceOffset(es []byte, row int) (offset int) {
	for _, e := range video.ScanElements(es, nil, true) {
		if int(e.Code) == row {
			offset = e.Start
			return
		}
	}
	panic("no such row")
}

// bytesReader returns a reader over data.
func bytesReader(data []byte) (r io.Reader) {
	r = bytes.NewReader(data)
	return
}

// readAll reads r to its end.
func readAll(r io.Reader) (data []byte, err error) {
	data, err = io.ReadAll(r)
	return
}

// fix runs fixer over data and returns the whole output.
func fix(t *testing.T, fixer types.Fixer, data []byte) (out []byte) {
	t.Helper()
	output, err := fixer.Fix(bytes.NewReader(data))
	if !assert.NoError(t, err) || !assert.NotNil(t, output) {
		return
	}
	out, err = io.ReadAll(output)
	assert.NoError(t, err)
	return
}

// videoUnits returns the units of the video stream of data.
func videoUnits(t *testing.T, data []byte) (units []*ts.Unit) {
	t.Helper()
	units, err := tstest.UnitsOf(data, testVideoPID)
	assert.NoError(t, err)
	return
}

// rowsOf returns the slice rows found in an elementary stream, in order.
func rowsOf(es []byte) (rows []int) {
	for _, e := range video.ScanElements(es, nil, true) {
		if e.Code >= 0x01 && e.Code <= 0xAF {
			rows = append(rows, int(e.Code))
		}
	}
	return
}

// sliceBytes returns the bytes of the slice of the given row of an
// elementary stream without its zero stuffing, or nil if it has none.
func sliceBytes(es []byte, row int) (slice []byte) {
	for _, e := range video.ScanElements(es, nil, true) {
		if int(e.Code) == row {
			slice = bytes.TrimRight(es[e.Start:e.End], "\x00")
			return
		}
	}
	return
}

// continuityErrorsOn counts the continuity errors of pid in data.
func continuityErrorsOn(data []byte, pid uint16) (n int) {
	for _, loss := range tstest.ContinuityErrors(data) {
		if loss.PID == pid {
			n++
		}
	}
	return
}

// allRows returns the rows 1 to testMBHeight.
func allRows() (rows []int) {
	for row := 1; row <= testMBHeight; row++ {
		rows = append(rows, row)
	}
	return
}
