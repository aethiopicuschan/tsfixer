package video

// vlc is a variable length code: the lowest size bits of bits.
type vlc struct {
	bits uint32
	size uint
}

// addressIncrements lists the codes of macroblock_address_increment for the
// values 1 to 33 (table B.1 of ISO/IEC 13818-2). Index 0 is unused.
var addressIncrements = [34]vlc{
	1:  {0x01, 1},
	2:  {0x03, 3},
	3:  {0x02, 3},
	4:  {0x03, 4},
	5:  {0x02, 4},
	6:  {0x03, 5},
	7:  {0x02, 5},
	8:  {0x07, 7},
	9:  {0x06, 7},
	10: {0x0B, 8},
	11: {0x0A, 8},
	12: {0x09, 8},
	13: {0x08, 8},
	14: {0x07, 8},
	15: {0x06, 8},
	16: {0x17, 10},
	17: {0x16, 10},
	18: {0x15, 10},
	19: {0x14, 10},
	20: {0x13, 10},
	21: {0x12, 10},
	22: {0x23, 11},
	23: {0x22, 11},
	24: {0x21, 11},
	25: {0x20, 11},
	26: {0x1F, 11},
	27: {0x1E, 11},
	28: {0x1D, 11},
	29: {0x1C, 11},
	30: {0x1B, 11},
	31: {0x1A, 11},
	32: {0x19, 11},
	33: {0x18, 11},
}

const (
	// maxAddressIncrement is the largest value a single
	// macroblock_address_increment code can express.
	maxAddressIncrement = 33
	// defaultQuantiserScaleCode is the quantiser_scale_code written into a
	// synthesized slice when the caller has no preference. The value has no
	// effect on the picture because the slice codes no coefficients; it only
	// must not be zero.
	defaultQuantiserScaleCode = 8
	// freeVBVDelay is the vbv_delay of a picture that does not take part in
	// the buffer model.
	freeVBVDelay = 0xFFFF
	// unusedFCode is the f_code of a vector kind a picture does not use.
	unusedFCode = 15
	// zeroVectorFCode is the f_code a synthesized picture announces for the
	// vectors it uses. Its zero vectors need no residual bits with any f_code.
	zeroVectorFCode = 1
)

// escapeAddressIncrement is macroblock_escape, which adds 33 to the
// macroblock_address_increment that follows it.
var escapeAddressIncrement = vlc{0x08, 11}

// Codes of macroblock_type for a macroblock that is predicted without coded
// coefficients (tables B.3 and B.4 of ISO/IEC 13818-2).
var (
	// typeForwardP is "MC, not coded" of a P picture.
	typeForwardP = vlc{0x1, 3}
	// typeForwardB is "forward, not coded" of a B picture.
	typeForwardB = vlc{0x2, 4}
	// typeBackwardB is "backward, not coded" of a B picture.
	typeBackwardB = vlc{0x2, 3}
)

// copySlice describes a synthesized slice that reproduces one macroblock row
// of a reference picture: every macroblock is predicted from the same
// position with a zero vector and carries no coefficients, so the row shows
// what the reference picture showed there.
type copySlice struct {
	// row is the 1-based macroblock row (slice_vertical_position).
	row int
	// mbWidth is the number of macroblocks in the row.
	mbWidth int
	// codingType is the picture_coding_type of the picture the slice goes
	// into: pictureTypeP or pictureTypeB. Such a slice cannot exist in an I
	// picture, which allows neither prediction nor skipped macroblocks.
	codingType uint8
	// backward selects, in a B picture, the reference picture that is
	// displayed after it instead of the one displayed before it.
	backward bool
	// framePredFrameDCT is frame_pred_frame_dct of the picture. It decides
	// whether the coded macroblocks carry a frame_motion_type.
	framePredFrameDCT bool
	// quantiserScaleCode is the quantiser_scale_code of the slice header
	// (1 to 31). Zero selects a default.
	quantiserScaleCode uint8
	// field makes the slice build both fields of the row from one field of
	// the reference picture (see fieldCopy). It needs frame_pred_frame_dct
	// to be 0.
	field fieldCopy
}

// fieldCopy tells which field of the reference picture a synthesized slice
// repeats.
//
// The two fields of an interlaced frame are taken a field period apart. A
// plain copy of the frame shows both of them again, so while the copy
// stands, a scene that was moving flips between two instants. A copy of
// one field into both fields of the picture shows a single instant.
type fieldCopy uint8

const (
	// fieldCopyNone copies the frame as it is: both fields, each from its own.
	fieldCopyNone fieldCopy = iota
	// fieldCopyTop builds both fields from the top field of the reference.
	fieldCopyTop
	// fieldCopyBottom builds both fields from the bottom field of the
	// reference.
	fieldCopyBottom
)

// appendCopySlice appends the slice described by s, start code included, to
// dst. It is only valid in a frame picture (picture_structure 3) of at most
// 2800 lines and with at most 175 macroblock rows.
//
// The slice follows 6.2.4 and 6.2.5 of ISO/IEC 13818-2. The first and the
// last macroblock of a slice cannot be skipped, so both are coded as
// "prediction without coefficients" with frame prediction and a zero vector;
// all macroblocks between them are skipped through the
// macroblock_address_increment of the last one. A skipped macroblock of a P
// picture is a zero vector frame prediction, and one of a B picture repeats
// the prediction of the macroblock in front of it, so the whole row is the
// same copy. The motion vector predictors are reset at the start of a slice
// and a zero differential (motion_code 0) has no residual whatever the
// f_code is, which makes the slice independent of the f_codes of the picture.
//
// A field copy (copySlice.field) codes every macroblock, because a skipped
// macroblock is always a frame prediction: each one has frame_motion_type
// "field-based" and two zero vectors, one for each field of the macroblock,
// whose motion_vertical_field_select both name the same field of the
// reference picture. That takes 12 bits for a macroblock.
func appendCopySlice(dst []byte, s copySlice) (out []byte) {
	w := newBitWriter(dst)
	w.sliceHeader(s.row, s.quantiserScaleCode)
	s.macroblock(w, 1)
	switch {
	case s.field != fieldCopyNone && !s.framePredFrameDCT:
		for range s.mbWidth - 1 {
			s.macroblock(w, 1)
		}
	case s.mbWidth > 1:
		s.macroblock(w, s.mbWidth-1)
	}
	out = w.bytes()
	return
}

// sliceHeader writes the start code and the header of a slice in the given
// 1-based row. A quantiserScaleCode of 0 selects a default.
func (w *bitWriter) sliceHeader(row int, quantiserScaleCode uint8) {
	w.startCode(byte(row))
	quantiser := quantiserScaleCode & 0x1F
	if quantiser == 0 {
		quantiser = defaultQuantiserScaleCode
	}
	w.write(uint32(quantiser), 5)
	w.write(0, 1) // extra_bit_slice (no intra_slice_flag)
}

// macroblock writes one coded macroblock that lies increment macroblocks
// behind the previous one (or at column increment-1 for the first of a slice).
func (s copySlice) macroblock(w *bitWriter, increment int) {
	for ; increment > maxAddressIncrement; increment -= maxAddressIncrement {
		w.write(escapeAddressIncrement.bits, escapeAddressIncrement.size)
	}
	w.write(addressIncrements[increment].bits, addressIncrements[increment].size)
	kind := typeForwardP
	if s.codingType == pictureTypeB {
		kind = typeForwardB
		if s.backward {
			kind = typeBackwardB
		}
	}
	w.write(kind.bits, kind.size)
	if s.field != fieldCopyNone && !s.framePredFrameDCT {
		w.write(0x1, 2) // frame_motion_type: field-based prediction
		for range 2 {
			w.flag(s.field == fieldCopyBottom) // motion_vertical_field_select
			w.write(1, 1)                      // motion_code, horizontal: 0
			w.write(1, 1)                      // motion_code, vertical: 0
		}
		return
	}
	if !s.framePredFrameDCT {
		w.write(0x2, 2) // frame_motion_type: frame-based prediction
	}
	w.write(1, 1) // motion_code, horizontal: 0
	w.write(1, 1) // motion_code, vertical: 0
}

// repeatPicture describes a synthesized frame picture that repeats a
// reference picture as a whole: the picture a decoder shows for it equals
// the reference picture it copies.
type repeatPicture struct {
	// temporalReference is the temporal_reference to write.
	temporalReference int
	// codingType is pictureTypeP or pictureTypeB. A P picture repeats the
	// previous reference picture and becomes a reference picture itself.
	codingType uint8
	// backward makes a B picture repeat the reference picture displayed
	// after it instead of the one displayed before it.
	backward bool
	// extension is the picture_coding_extension to imitate, normally the
	// one of a neighbouring picture: field order, repeat_first_field,
	// progressive_frame and the other flags are taken from it. The f_codes,
	// picture_structure, concealment_motion_vectors and
	// composite_display_flag are set by the synthesis.
	extension pictureCodingExtension
	// mbWidth is the number of macroblocks in a row (sequence.mbWidth).
	mbWidth int
	// mbHeight is the number of macroblock rows (sequence.mbHeight).
	mbHeight int
	// field makes the picture repeat one field of the reference picture
	// in both of its fields instead of the frame (see fieldCopy). It is
	// ignored if extension has frame_pred_frame_dct set, which rules out
	// field prediction.
	field fieldCopy
}

// appendRepeatPicture appends the coded picture described by p to dst: a
// picture_header, a picture_coding_extension and one copy slice for every
// macroblock row. Sequence and group headers are not written. At 1440x1080
// the picture takes about 700 bytes, and about 9.5 kB as a field copy.
func appendRepeatPicture(dst []byte, p repeatPicture) (out []byte) {
	out = appendPictureHeader(dst, pictureHeader{
		temporalReference: p.temporalReference,
		codingType:        p.codingType,
		vbvDelay:          freeVBVDelay,
	})
	extension := p.extension
	extension.fCode = [2][2]uint8{
		{zeroVectorFCode, zeroVectorFCode},
		{unusedFCode, unusedFCode},
	}
	if p.codingType == pictureTypeB {
		// A B picture announces both kinds of vectors even if it uses one.
		extension.fCode[1] = extension.fCode[0]
	}
	extension.pictureStructure = structureFrame
	extension.concealmentMotionVectors = false
	extension.compositeDisplay = false
	out = appendPictureCodingExtension(out, extension)
	for row := 1; row <= p.mbHeight; row++ {
		out = appendCopySlice(out, copySlice{
			row:               row,
			mbWidth:           p.mbWidth,
			codingType:        p.codingType,
			backward:          p.backward,
			framePredFrameDCT: extension.framePredFrameDCT,
			field:             p.field,
		})
	}
	return
}
