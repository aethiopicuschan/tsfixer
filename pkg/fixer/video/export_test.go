package video

import (
	"io"

	"github.com/aethiopicuschan/m2vsyntax"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

// Constants of the MPEG-2 video syntax, exported for tests.
const (
	CodePicture     = codePicture
	CodeUserData    = codeUserData
	CodeSequence    = codeSequence
	CodeExtension   = codeExtension
	CodeSequenceEnd = codeSequenceEnd
	CodeGroup       = codeGroup
	PictureTypeI    = pictureTypeI
	PictureTypeP    = pictureTypeP
	PictureTypeB    = pictureTypeB
	StructureTop    = structureTopField
	StructureBottom = structureBottomField
	StructureFrame  = structureFrame
	TrimStuffing    = trimStuffing
	UnknownDelta    = unknownDelta
	UnknownCount    = unknownCount
)

// BitField is a value and the number of bits it is written with.
type BitField struct {
	Value uint32
	Size  uint
}

// WriteBits writes fields with a bitWriter behind dst and returns the aligned result.
func WriteBits(dst []byte, fields ...BitField) (out []byte) {
	w := newBitWriter(dst)
	for _, field := range fields {
		w.write(field.Value, field.Size)
	}
	out = w.bytes()
	return
}

// ReadBits reads fields of the given sizes with a bitReader.
func ReadBits(data []byte, sizes ...uint) (values []uint32, consumed int, overrun bool) {
	r := newBitReader(data)
	for _, size := range sizes {
		values = append(values, r.read(size))
	}
	consumed = r.consumed()
	overrun = r.overrun
	return
}

// Element mirrors element.
type Element struct {
	Code       byte
	Start      int
	End        int
	Segment    int
	Terminated bool
}

// ScanElements exposes scanElements.
func ScanElements(payload []byte, boundaries []int, cleanEnd bool) (elements []Element) {
	for _, e := range scanElements(nil, payload, boundaries, cleanEnd) {
		elements = append(elements, Element{Code: e.code, Start: e.start, End: e.end, Segment: e.segment, Terminated: e.terminated})
	}
	return
}

// Sequence mirrors sequence.
type Sequence struct {
	Width       int
	Height      int
	MBWidth     int
	MBHeight    int
	Progressive bool
	FramePeriod int64
	Addressable bool
}

// ParseSequence parses the data behind the start codes of a sequence_header
// and of its sequence_extension.
func ParseSequence(header []byte, extension []byte) (s Sequence, headerSize int, ok bool) {
	h, headerSize, ok := parseSequenceHeader(header)
	if !ok {
		return
	}
	e, _, ok := parseSequenceExtension(extension)
	if !ok {
		return
	}
	q := newSequence(h, e)
	s = Sequence{Width: q.width, Height: q.height, MBWidth: q.mbWidth, MBHeight: q.mbHeight, Progressive: q.progressive, FramePeriod: q.framePeriod, Addressable: q.addressable()}
	return
}

// ParseGroupHeader exposes parseGroupHeader.
func ParseGroupHeader(data []byte) (timeCode uint32, closedGOP bool, brokenLink bool, ok bool) {
	h, _, ok := parseGroupHeader(data)
	timeCode, closedGOP, brokenLink = h.timeCode, h.closedGOP, h.brokenLink
	return
}

// PictureHeader mirrors pictureHeader.
type PictureHeader struct {
	TemporalReference int
	CodingType        uint8
	VBVDelay          uint16
}

// AppendPictureHeader exposes appendPictureHeader.
func AppendPictureHeader(dst []byte, h PictureHeader) (out []byte) {
	out = appendPictureHeader(dst, pictureHeader{temporalReference: h.TemporalReference, codingType: h.CodingType, vbvDelay: h.VBVDelay})
	return
}

// ParsePictureHeader exposes parsePictureHeader.
func ParsePictureHeader(data []byte) (h PictureHeader, size int, ok bool) {
	p, size, ok := parsePictureHeader(data)
	h = PictureHeader{TemporalReference: p.temporalReference, CodingType: p.codingType, VBVDelay: p.vbvDelay}
	return
}

// PictureCodingExtension mirrors pictureCodingExtension.
type PictureCodingExtension struct {
	FCode                    [2][2]uint8
	IntraDCPrecision         uint8
	PictureStructure         uint8
	TopFieldFirst            bool
	FramePredFrameDCT        bool
	ConcealmentMotionVectors bool
	QScaleType               bool
	IntraVLCFormat           bool
	AlternateScan            bool
	RepeatFirstField         bool
	Chroma420Type            bool
	ProgressiveFrame         bool
	CompositeDisplay         bool
}

// internal converts e to the type of the package.
func (e PictureCodingExtension) internal() (out pictureCodingExtension) {
	out = pictureCodingExtension{
		fCode:                    e.FCode,
		intraDCPrecision:         e.IntraDCPrecision,
		pictureStructure:         e.PictureStructure,
		topFieldFirst:            e.TopFieldFirst,
		framePredFrameDCT:        e.FramePredFrameDCT,
		concealmentMotionVectors: e.ConcealmentMotionVectors,
		qScaleType:               e.QScaleType,
		intraVLCFormat:           e.IntraVLCFormat,
		alternateScan:            e.AlternateScan,
		repeatFirstField:         e.RepeatFirstField,
		chroma420Type:            e.Chroma420Type,
		progressiveFrame:         e.ProgressiveFrame,
		compositeDisplay:         e.CompositeDisplay,
	}
	return
}

// exportExtension converts e to its exported mirror.
func exportExtension(e pictureCodingExtension) (out PictureCodingExtension) {
	out = PictureCodingExtension{
		FCode:                    e.fCode,
		IntraDCPrecision:         e.intraDCPrecision,
		PictureStructure:         e.pictureStructure,
		TopFieldFirst:            e.topFieldFirst,
		FramePredFrameDCT:        e.framePredFrameDCT,
		ConcealmentMotionVectors: e.concealmentMotionVectors,
		QScaleType:               e.qScaleType,
		IntraVLCFormat:           e.intraVLCFormat,
		AlternateScan:            e.alternateScan,
		RepeatFirstField:         e.repeatFirstField,
		Chroma420Type:            e.chroma420Type,
		ProgressiveFrame:         e.progressiveFrame,
		CompositeDisplay:         e.compositeDisplay,
	}
	return
}

// AppendPictureCodingExtension exposes appendPictureCodingExtension.
func AppendPictureCodingExtension(dst []byte, e PictureCodingExtension) (out []byte) {
	out = appendPictureCodingExtension(dst, e.internal())
	return
}

// ParsePictureCodingExtension exposes parsePictureCodingExtension.
func ParsePictureCodingExtension(data []byte) (e PictureCodingExtension, size int, ok bool) {
	p, size, ok := parsePictureCodingExtension(data)
	e = exportExtension(p)
	return
}

// CopySlice mirrors copySlice.
type CopySlice struct {
	Row                int
	MBWidth            int
	CodingType         uint8
	Backward           bool
	FramePredFrameDCT  bool
	QuantiserScaleCode uint8
	// Field is 0 for a frame copy, 1 for a copy of the top field and 2 for
	// a copy of the bottom field.
	Field uint8
}

// AppendCopySlice exposes appendCopySlice.
func AppendCopySlice(dst []byte, s CopySlice) (out []byte) {
	out = appendCopySlice(dst, copySlice{
		row:                s.Row,
		mbWidth:            s.MBWidth,
		codingType:         s.CodingType,
		backward:           s.Backward,
		framePredFrameDCT:  s.FramePredFrameDCT,
		quantiserScaleCode: s.QuantiserScaleCode,
		field:              fieldCopy(s.Field),
	})
	return
}

// CheckSlice parses a slice of a picture with the given coding type and
// picture_coding_extension in rows of mbWidth macroblocks. data holds the
// bytes behind the slice start code.
func CheckSlice(codingType uint8, e PictureCodingExtension, mbWidth int, data []byte) (slice m2vsyntax.Slice, err error) {
	err = slice.Parse(data, m2vsyntax.Picture{
		CodingType:               m2vsyntax.PictureCodingType(codingType),
		Structure:                m2vsyntax.PictureStructure(e.PictureStructure),
		FCode:                    e.FCode,
		FramePredFrameDCT:        e.FramePredFrameDCT,
		ConcealmentMotionVectors: e.ConcealmentMotionVectors,
		IntraVLCFormat:           e.IntraVLCFormat,
		ChromaFormat:             m2vsyntax.Chroma420,
		MBWidth:                  mbWidth,
	})
	return
}

// Prediction mirrors prediction.
type Prediction struct {
	Directions [2]bool
	Field      bool
	Vectors    [2][2]m2vsyntax.MotionVector
	Selects    [2][2]uint8
}

// PredictedSlice mirrors predictedSlice.
type PredictedSlice struct {
	Row                int
	CodingType         uint8
	FCode              [2][2]uint8
	FramePredFrameDCT  bool
	QuantiserScaleCode uint8
	Predictions        []Prediction
}

// AppendPredictedSlice exposes appendPredictedSlice.
func AppendPredictedSlice(dst []byte, s PredictedSlice) (out []byte) {
	internal := predictedSlice{
		row:                s.Row,
		codingType:         s.CodingType,
		fCode:              s.FCode,
		framePredFrameDCT:  s.FramePredFrameDCT,
		quantiserScaleCode: s.QuantiserScaleCode,
	}
	for _, p := range s.Predictions {
		internal.predictions = append(internal.predictions, prediction{directions: p.Directions, field: p.Field, vectors: p.Vectors, selects: p.Selects})
	}
	out = appendPredictedSlice(dst, internal)
	return
}

// AddressIncrement returns the code of macroblock_address_increment for a
// value from 1 to 33, and the escape code for 0.
func AddressIncrement(value int) (bits uint32, size uint) {
	code := escapeAddressIncrement
	if value > 0 {
		code = addressIncrements[value]
	}
	bits, size = code.bits, code.size
	return
}

// RepeatPicture mirrors repeatPicture.
type RepeatPicture struct {
	TemporalReference int
	CodingType        uint8
	Backward          bool
	Extension         PictureCodingExtension
	MBWidth           int
	MBHeight          int
	// Field is 0 for a frame copy, 1 for a copy of the top field and 2 for
	// a copy of the bottom field.
	Field uint8
}

// AppendRepeatPicture exposes appendRepeatPicture.
func AppendRepeatPicture(dst []byte, p RepeatPicture) (out []byte) {
	out = appendRepeatPicture(dst, repeatPicture{
		temporalReference: p.TemporalReference,
		codingType:        p.CodingType,
		backward:          p.Backward,
		extension:         p.Extension.internal(),
		mbWidth:           p.MBWidth,
		mbHeight:          p.MBHeight,
		field:             fieldCopy(p.Field),
	})
	return
}

// Picture mirrors picture.
type Picture struct {
	CodingType        uint8
	TemporalReference int
	Decodable         bool
	Group             bool
	HasSequence       bool
	MBWidth           int
	Rows              []bool
	Missing           int
	Backward          bool
}

// Assessment mirrors assessment.
type Assessment struct {
	Codes       []byte
	Intact      []bool
	Owners      []int
	Pictures    []Picture
	Damaged     bool
	Orphans     bool
	Untouchable bool
	NextDelta   int64
	LostAfter   int
}

// Assess runs the assessor over units in order, each with its successor as
// the next unit, and returns one Assessment per unit.
func Assess(units []*ts.Unit) (assessments []Assessment) {
	c := assessor{}
	var state decodeState
	for i, u := range units {
		var next *ts.Unit
		if i+1 < len(units) {
			next = units[i+1]
		}
		a := c.assess(u, state, next)
		state = a.after
		out := Assessment{Damaged: a.damaged, Orphans: a.orphans, Untouchable: a.untouchable, NextDelta: a.nextDelta, LostAfter: a.lostAfter}
		for _, p := range a.parts {
			out.Codes = append(out.Codes, p.code)
			out.Intact = append(out.Intact, p.intact)
			out.Owners = append(out.Owners, p.picture)
		}
		for _, p := range a.pictures {
			out.Pictures = append(out.Pictures, Picture{
				CodingType:        p.header.codingType,
				TemporalReference: p.header.temporalReference,
				Decodable:         p.decodable,
				Group:             p.group,
				HasSequence:       p.hasSequence,
				MBWidth:           p.sequence.mbWidth,
				Rows:              p.rows,
				Missing:           p.missing,
				Backward:          p.backward,
			})
		}
		assessments = append(assessments, out)
	}
	return
}

// SliceStartsRow exposes sliceStartsRow.
func SliceStartsRow(data []byte) (ok bool) {
	ok = sliceStartsRow(data)
	return
}

// behindStrategy keeps every unit and adds a PES packet ahead of or behind
// the units with the given numbers.
type behindStrategy struct {
	ahead   map[int]ts.PES
	behind  map[int]ts.PES
	replace map[int]ts.PES
	count   int
}

// conceal implements strategy.
func (s *behindStrategy) conceal(a *assessment) (out outcome) {
	out.keep = true
	if pes, ok := s.replace[s.count]; ok {
		out.keep = false
		out.pes = []ts.PES{pes}
	}
	if pes, ok := s.ahead[s.count]; ok {
		out.ahead = []ts.PES{pes}
	}
	if pes, ok := s.behind[s.count]; ok {
		out.behind = []ts.PES{pes}
	}
	s.count++
	return
}

// TransformBehind runs the shared handler with a strategy that keeps every
// unit, except that the units numbered in replace are replaced, and adds the
// PES packets of ahead right in front of and those of behind right behind
// the units with their numbers.
func TransformBehind(input io.Reader, replace map[int]ts.PES, ahead map[int]ts.PES, behind map[int]ts.PES) (output io.Reader) {
	output = transform(input, func() (s strategy) {
		s = &behindStrategy{ahead: ahead, behind: behind, replace: replace}
		return
	})
	return
}

// AppendIntraSlice exposes appendIntraSlice.
func AppendIntraSlice(dst []byte, row int, data []byte, slice *m2vsyntax.Slice) (out []byte) {
	out = appendIntraSlice(dst, row, data, slice)
	return
}
