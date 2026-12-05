package video

import (
	"bytes"
)

// Start code values of ISO/IEC 13818-2 (the byte behind the 00 00 01 prefix).
const (
	// codePicture is picture_start_code.
	codePicture byte = 0x00
	// codeSliceFirst is the slice_start_code of macroblock row 1.
	codeSliceFirst byte = 0x01
	// codeSliceLast is the highest slice_start_code.
	codeSliceLast byte = 0xAF
	// codeUserData is user_data_start_code.
	codeUserData byte = 0xB2
	// codeSequence is sequence_header_code.
	codeSequence byte = 0xB3
	// codeExtension is extension_start_code.
	codeExtension byte = 0xB5
	// codeSequenceEnd is sequence_end_code.
	codeSequenceEnd byte = 0xB7
	// codeGroup is group_start_code.
	codeGroup byte = 0xB8
)

// Values of extension_start_code_identifier.
const (
	// extensionSequence identifies sequence_extension.
	extensionSequence uint8 = 1
	// extensionPictureCoding identifies picture_coding_extension.
	extensionPictureCoding uint8 = 8
)

// Values of picture_coding_type.
const (
	// pictureTypeI is an intra coded picture.
	pictureTypeI uint8 = 1
	// pictureTypeP is a predictive coded picture.
	pictureTypeP uint8 = 2
	// pictureTypeB is a bidirectionally predictive coded picture.
	pictureTypeB uint8 = 3
)

// Values of picture_structure.
const (
	// structureTopField is a field picture holding the top field.
	structureTopField uint8 = 1
	// structureBottomField is a field picture holding the bottom field.
	structureBottomField uint8 = 2
	// structureFrame is a frame picture.
	structureFrame uint8 = 3
)

const (
	// startCodeSize is the size of a start code: the prefix and the code byte.
	startCodeSize = 4
	// maxSliceRows is the number of macroblock rows slice_start_code can
	// address without slice_vertical_position_extension.
	maxSliceRows = int(codeSliceLast)
	// ticksPerSecond is the resolution of PTS and DTS.
	ticksPerSecond = 90000
)

// startCodePrefix is the start_code_prefix of ISO/IEC 13818-2.
var startCodePrefix = []byte{0x00, 0x00, 0x01}

// element is one start code and the bytes that belong to it, up to the next
// start code. All offsets index the payload that was scanned.
type element struct {
	// code is the start code value.
	code byte
	// start is the offset of the start code prefix.
	start int
	// end is the offset behind the last byte: the next start code of the
	// same segment, or the end of the segment.
	end int
	// segment is the index of the run between two boundaries the element
	// lies in (0 is the run in front of the first boundary).
	segment int
	// terminated reports that the element is followed by a start code in
	// its own segment, which is the only proof that nothing behind its start
	// code is missing. The last element of a payload that ends without a
	// boundary is terminated if the scan was told so (see scanElements).
	terminated bool
}

// isSlice reports whether the element is a slice.
func (e element) isSlice() (ok bool) {
	ok = e.code >= codeSliceFirst && e.code <= codeSliceLast
	return
}

// row returns the 1-based macroblock row of a slice element
// (slice_vertical_position).
func (e element) row() (row int) {
	row = int(e.code)
	return
}

// data returns the bytes of the element behind its start code.
func (e element) data(payload []byte) (data []byte) {
	data = payload[min(e.start+startCodeSize, e.end):e.end]
	return
}

// scanElements splits payload into its start code elements. boundaries are
// the ascending offsets at which data is or may be missing (the gaps of a
// ts.Unit, or ts.Unit.Boundaries to include its suspects): start codes are searched in each run between two boundaries separately and
// never across one, because the bytes around a loss can form a start code
// that was never sent and can hide one that was. Bytes in front of the first
// start code of a run belong to no element.
//
// cleanEnd tells whether the element that reaches the end of payload counts
// as terminated when no boundary sits there, which is true when the next PES
// packet followed without a loss.
func scanElements(dst []element, payload []byte, boundaries []int, cleanEnd bool) (elements []element) {
	elements = dst[:0]
	segment, start := 0, 0
	scan := func(end int, boundary bool) {
		first := len(elements)
		for pos := start; ; {
			index := bytes.Index(payload[pos:end], startCodePrefix)
			if index < 0 || pos+index+startCodeSize > end {
				break
			}
			pos += index
			if n := len(elements); n > first {
				elements[n-1].end = pos
				elements[n-1].terminated = true
			}
			elements = append(elements, element{code: payload[pos+3], start: pos, end: end, segment: segment})
			pos += startCodeSize - 1
		}
		if n := len(elements); n > first && !boundary {
			elements[n-1].terminated = cleanEnd
		}
		segment++
		start = end
	}
	for _, boundary := range boundaries {
		if boundary < start || boundary > len(payload) {
			continue
		}
		scan(boundary, true)
	}
	if start < len(payload) {
		scan(len(payload), false)
	}
	return
}

// onlyZeros reports whether data holds nothing but zero stuffing.
func onlyZeros(data []byte) (ok bool) {
	for _, b := range data {
		if b != 0 {
			return
		}
	}
	ok = true
	return
}

// sequenceHeader holds the fields of sequence_header that matter here.
type sequenceHeader struct {
	// horizontalSize is the 12-bit horizontal_size_value.
	horizontalSize int
	// verticalSize is the 12-bit vertical_size_value.
	verticalSize int
	// frameRateCode is frame_rate_code.
	frameRateCode uint8
}

// parseSequenceHeader parses the bytes behind sequence_header_code. size is
// the number of bytes the header occupies, the quantiser matrices included.
func parseSequenceHeader(data []byte) (header sequenceHeader, size int, ok bool) {
	r := newBitReader(data)
	header.horizontalSize = int(r.read(12))
	header.verticalSize = int(r.read(12))
	r.read(4) // aspect_ratio_information
	header.frameRateCode = uint8(r.read(4))
	r.read(18) // bit_rate_value
	marker := r.flag()
	r.read(10) // vbv_buffer_size_value
	r.read(1)  // constrained_parameters_flag
	if r.flag() {
		// intra_quantiser_matrix
		r.pos += 64 * 8
	}
	if r.flag() {
		// non_intra_quantiser_matrix
		r.pos += 64 * 8
	}
	size = r.consumed()
	ok = marker && size <= len(data) && !r.overrun &&
		header.horizontalSize > 0 && header.verticalSize > 0
	return
}

// sequenceExtension holds the fields of sequence_extension that matter here.
type sequenceExtension struct {
	// progressiveSequence is progressive_sequence.
	progressiveSequence bool
	// chromaFormat is chroma_format (1 is 4:2:0).
	chromaFormat uint8
	// horizontalSizeExtension is horizontal_size_extension.
	horizontalSizeExtension int
	// verticalSizeExtension is vertical_size_extension.
	verticalSizeExtension int
	// frameRateExtensionN is frame_rate_extension_n.
	frameRateExtensionN int
	// frameRateExtensionD is frame_rate_extension_d.
	frameRateExtensionD int
}

// sequenceExtensionSize is the number of bytes of sequence_extension behind
// extension_start_code.
const sequenceExtensionSize = 6

// parseSequenceExtension parses the bytes behind extension_start_code of a
// sequence_extension.
func parseSequenceExtension(data []byte) (extension sequenceExtension, size int, ok bool) {
	r := newBitReader(data)
	identifier := uint8(r.read(4))
	r.read(8) // profile_and_level_indication
	extension.progressiveSequence = r.flag()
	extension.chromaFormat = uint8(r.read(2))
	extension.horizontalSizeExtension = int(r.read(2))
	extension.verticalSizeExtension = int(r.read(2))
	r.read(12) // bit_rate_extension
	marker := r.flag()
	r.read(8) // vbv_buffer_size_extension
	r.read(1) // low_delay
	extension.frameRateExtensionN = int(r.read(2))
	extension.frameRateExtensionD = int(r.read(5))
	size = sequenceExtensionSize
	ok = identifier == extensionSequence && marker && !r.overrun
	return
}

// sequence describes the coded video sequence a picture belongs to: the
// combination of a sequence_header and its sequence_extension.
type sequence struct {
	// width is the luminance width in samples.
	width int
	// height is the luminance height in lines.
	height int
	// mbWidth is the number of macroblocks in a row.
	mbWidth int
	// mbHeight is the number of macroblock rows of a frame picture, which
	// is the number of slice rows a complete frame picture has.
	mbHeight int
	// progressive is progressive_sequence.
	progressive bool
	// chromaFormat is chroma_format (chromaFormat420 for 4:2:0).
	chromaFormat uint8
	// framePeriod is the duration of a frame in 90 kHz ticks (3003 at
	// 29.97 Hz), or 0 if frame_rate_code is not usable.
	framePeriod int64
}

// frameRates lists numerator and denominator of the frame rate for each
// frame_rate_code (table 6-4 of ISO/IEC 13818-2).
var frameRates = [16][2]int64{
	1: {24000, 1001},
	2: {24, 1},
	3: {25, 1},
	4: {30000, 1001},
	5: {30, 1},
	6: {50, 1},
	7: {60000, 1001},
	8: {60, 1},
}

// newSequence combines a sequence_header with its sequence_extension.
func newSequence(header sequenceHeader, extension sequenceExtension) (s sequence) {
	s.width = extension.horizontalSizeExtension<<12 | header.horizontalSize
	s.height = extension.verticalSizeExtension<<12 | header.verticalSize
	s.progressive = extension.progressiveSequence
	s.chromaFormat = extension.chromaFormat
	s.mbWidth = (s.width + 15) / 16
	if s.progressive {
		s.mbHeight = (s.height + 15) / 16
	} else {
		s.mbHeight = 2 * ((s.height + 31) / 32)
	}
	if rate := frameRates[header.frameRateCode&0x0F]; rate[0] > 0 {
		numerator := rate[0] * int64(extension.frameRateExtensionN+1)
		denominator := rate[1] * int64(extension.frameRateExtensionD+1)
		s.framePeriod = (ticksPerSecond*denominator + numerator/2) / numerator
	}
	return
}

// addressable reports whether every macroblock row of a frame picture can be
// named by a slice_start_code alone, that is, the picture is at most 2800
// lines high and needs no slice_vertical_position_extension.
func (s sequence) addressable() (ok bool) {
	ok = s.mbWidth > 0 && s.mbHeight > 0 && s.mbHeight <= maxSliceRows && s.height <= 2800
	return
}

// groupHeader holds the fields of group_of_pictures_header.
type groupHeader struct {
	// timeCode is the 25-bit time_code.
	timeCode uint32
	// closedGOP is closed_gop: the B pictures in front of the first
	// reference picture do not use the previous group.
	closedGOP bool
	// brokenLink is broken_link.
	brokenLink bool
}

// groupHeaderSize is the number of bytes of group_of_pictures_header behind
// group_start_code.
const groupHeaderSize = 4

// parseGroupHeader parses the bytes behind group_start_code.
func parseGroupHeader(data []byte) (header groupHeader, size int, ok bool) {
	r := newBitReader(data)
	header.timeCode = r.read(25)
	header.closedGOP = r.flag()
	header.brokenLink = r.flag()
	size = groupHeaderSize
	ok = !r.overrun
	return
}

// pictureHeader holds the fields of picture_header.
type pictureHeader struct {
	// temporalReference is the 10-bit temporal_reference, the display
	// position of the picture within its group of pictures.
	temporalReference int
	// codingType is picture_coding_type (pictureTypeI, P or B).
	codingType uint8
	// vbvDelay is vbv_delay.
	vbvDelay uint16
}

// parsePictureHeader parses the bytes behind picture_start_code. The MPEG-1
// vector fields are skipped: MPEG-2 carries the f_codes in the
// picture_coding_extension.
func parsePictureHeader(data []byte) (header pictureHeader, size int, ok bool) {
	r := newBitReader(data)
	header.temporalReference = int(r.read(10))
	header.codingType = uint8(r.read(3))
	header.vbvDelay = uint16(r.read(16))
	if header.codingType == pictureTypeP || header.codingType == pictureTypeB {
		r.read(4) // full_pel_forward_vector, forward_f_code
	}
	if header.codingType == pictureTypeB {
		r.read(4) // full_pel_backward_vector, backward_f_code
	}
	for r.flag() && !r.overrun {
		r.read(8) // extra_information_picture
	}
	size = r.consumed()
	ok = !r.overrun && header.codingType >= pictureTypeI && header.codingType <= pictureTypeB
	return
}

// appendPictureHeader appends a picture_header, start code included, the way
// MPEG-2 requires it: no full pel vectors and both MPEG-1 f_codes set to 7.
func appendPictureHeader(dst []byte, header pictureHeader) (out []byte) {
	w := newBitWriter(dst)
	w.startCode(codePicture)
	w.write(uint32(header.temporalReference), 10)
	w.write(uint32(header.codingType), 3)
	w.write(uint32(header.vbvDelay), 16)
	if header.codingType == pictureTypeP || header.codingType == pictureTypeB {
		w.write(0, 1) // full_pel_forward_vector
		w.write(7, 3) // forward_f_code
	}
	if header.codingType == pictureTypeB {
		w.write(0, 1) // full_pel_backward_vector
		w.write(7, 3) // backward_f_code
	}
	w.write(0, 1) // extra_bit_picture
	out = w.bytes()
	return
}

// pictureCodingExtension holds the fields of picture_coding_extension.
type pictureCodingExtension struct {
	// fCode is f_code[s][t]: s is 0 for forward and 1 for backward vectors,
	// t is 0 for the horizontal and 1 for the vertical component. Unused
	// entries are 15.
	fCode [2][2]uint8
	// intraDCPrecision is intra_dc_precision.
	intraDCPrecision uint8
	// pictureStructure is picture_structure (structureFrame or a field).
	pictureStructure uint8
	// topFieldFirst is top_field_first.
	topFieldFirst bool
	// framePredFrameDCT is frame_pred_frame_dct. If it is not set, every
	// macroblock with a motion vector carries a frame_motion_type.
	framePredFrameDCT bool
	// concealmentMotionVectors is concealment_motion_vectors.
	concealmentMotionVectors bool
	// qScaleType is q_scale_type.
	qScaleType bool
	// intraVLCFormat is intra_vlc_format.
	intraVLCFormat bool
	// alternateScan is alternate_scan.
	alternateScan bool
	// repeatFirstField is repeat_first_field.
	repeatFirstField bool
	// chroma420Type is chroma_420_type.
	chroma420Type bool
	// progressiveFrame is progressive_frame.
	progressiveFrame bool
	// compositeDisplay is composite_display_flag. The composite fields
	// themselves are not kept.
	compositeDisplay bool
}

// parsePictureCodingExtension parses the bytes behind extension_start_code
// of a picture_coding_extension.
func parsePictureCodingExtension(data []byte) (extension pictureCodingExtension, size int, ok bool) {
	r := newBitReader(data)
	identifier := uint8(r.read(4))
	for s := range 2 {
		for t := range 2 {
			extension.fCode[s][t] = uint8(r.read(4))
		}
	}
	extension.intraDCPrecision = uint8(r.read(2))
	extension.pictureStructure = uint8(r.read(2))
	extension.topFieldFirst = r.flag()
	extension.framePredFrameDCT = r.flag()
	extension.concealmentMotionVectors = r.flag()
	extension.qScaleType = r.flag()
	extension.intraVLCFormat = r.flag()
	extension.alternateScan = r.flag()
	extension.repeatFirstField = r.flag()
	extension.chroma420Type = r.flag()
	extension.progressiveFrame = r.flag()
	extension.compositeDisplay = r.flag()
	if extension.compositeDisplay {
		r.read(20) // v_axis, field_sequence, sub_carrier, burst_amplitude, sub_carrier_phase
	}
	size = r.consumed()
	ok = identifier == extensionPictureCoding && !r.overrun && extension.pictureStructure != 0
	return
}

// appendPictureCodingExtension appends a picture_coding_extension, start
// code included. composite_display_flag is always written as 0.
func appendPictureCodingExtension(dst []byte, extension pictureCodingExtension) (out []byte) {
	w := newBitWriter(dst)
	w.startCode(codeExtension)
	w.write(uint32(extensionPictureCoding), 4)
	for s := range 2 {
		for t := range 2 {
			w.write(uint32(extension.fCode[s][t]), 4)
		}
	}
	w.write(uint32(extension.intraDCPrecision), 2)
	w.write(uint32(extension.pictureStructure), 2)
	w.flag(extension.topFieldFirst)
	w.flag(extension.framePredFrameDCT)
	w.flag(extension.concealmentMotionVectors)
	w.flag(extension.qScaleType)
	w.flag(extension.intraVLCFormat)
	w.flag(extension.alternateScan)
	w.flag(extension.repeatFirstField)
	w.flag(extension.chroma420Type)
	w.flag(extension.progressiveFrame)
	w.write(0, 1) // composite_display_flag
	out = w.bytes()
	return
}

// extensionIdentifier returns the extension_start_code_identifier of the
// data behind an extension_start_code, or 0 if there is none.
func extensionIdentifier(data []byte) (identifier uint8) {
	if len(data) > 0 {
		identifier = data[0] >> 4
	}
	return
}

// sliceStartsRow reports whether the slice whose data behind the start code
// is given begins with the first macroblock of its row, that is, whether
// the macroblock_address_increment of its first macroblock is 1.
func sliceStartsRow(data []byte) (ok bool) {
	r := newBitReader(data)
	r.read(5) // quantiser_scale_code
	if r.flag() {
		// intra_slice_flag was set: intra_slice, reserved_bits and any
		// number of extra_information_slice bytes follow.
		r.read(8)
		for r.flag() && !r.overrun {
			r.read(8)
		}
	}
	ok = r.flag() && !r.overrun
	return
}
