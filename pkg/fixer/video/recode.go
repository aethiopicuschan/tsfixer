package video

import (
	"bytes"

	"github.com/aethiopicuschan/m2vsyntax"
)

// Codes of macroblock_type for an intra macroblock in an I picture (table B.2
// of ISO/IEC 13818-2) and in a P picture (table B.3), without and with a
// quantiser_scale_code behind it.
var (
	typeIntraI      = vlc{0x1, 1}
	typeIntraQuantI = vlc{0x1, 2}
	typeIntraP      = vlc{0x3, 5}
	typeIntraQuantP = vlc{0x1, 6}
)

// recodable reports whether an I picture that lacks rows can be turned into
// a P picture by appendRecoded.
func recodable(pic *picture) (ok bool) {
	ok = pic.header.codingType == pictureTypeI && pic.verifiable() && pic.missing < len(pic.rows)
	return
}

// appendRecoded appends a recodable I picture to dst as a P picture: its
// missing rows can then be predicted from the reference picture in front of
// it, which an I picture does not allow. They follow motion, or are unmoved
// copies if it is nil. ok is false if a slice cannot be read.
//
// Nothing is decoded or encoded for this. An intra macroblock is written the
// same way in both types of pictures except for its macroblock_type, so the
// intact rows keep their content to the bit. The sequence_header in front of
// the picture stays. The group_of_pictures_header has to go, since it must be
// followed by an I picture, so temporalReference has to continue the numbering
// of the group before.
func appendRecoded(dst []byte, a *assessment, pic *picture, temporalReference int, motion *motionField) (payload []byte, ok bool) {
	source := a.unit.Payload
	payload = dst
	header := pic.header
	header.codingType = pictureTypeP
	header.temporalReference = temporalReference
	extension := pic.extension
	if !extension.concealmentMotionVectors {
		// The vectors are those of the new rows alone.
		extension.fCode = [2][2]uint8{{zeroVectorFCode, zeroVectorFCode}, {unusedFCode, unusedFCode}}
		if motion != nil {
			extension.fCode[m2vsyntax.Forward] = motion.pic.extension.fCode[m2vsyntax.Forward]
		}
	}
	// group tells that the parts belong to the group_of_pictures_header.
	group := false
	for i := pic.first; i < pic.firstSlice; i++ {
		p := &a.parts[i]
		switch {
		case !p.intact:
		case p.code == codeGroup:
			group = true
		case p.code == codePicture:
			group = false
			payload = appendPictureHeader(payload, header)
		case p.code == codeExtension && extensionIdentifier(p.data(source)) == extensionPictureCoding:
			payload = appendPictureCodingExtension(payload, extension)
		case !group:
			payload = append(payload, source[p.start:p.end]...)
		}
	}
	var slice m2vsyntax.Slice
	for row := 1; row <= len(pic.rows); row++ {
		if !pic.rows[row-1] {
			payload = appendMissingRow(payload, pic, row, pictureTypeP, extension, motion)
			continue
		}
		for i := pic.firstSlice; i < pic.last; i++ {
			p := &a.parts[i]
			if !p.isSlice() || p.row() != row {
				continue
			}
			data := p.data(source)
			if slice.Parse(data, pic.syntax) != nil {
				return
			}
			payload = appendIntraSlice(payload, row, data, &slice)
		}
	}
	ok = true
	return
}

// appendIntraSlice appends a slice of an I picture to dst with the codes a P
// picture has for its macroblocks. data is the slice behind its start code
// and slice what was read from it.
func appendIntraSlice(dst []byte, row int, data []byte, slice *m2vsyntax.Slice) (out []byte) {
	w := newBitWriter(dst)
	w.startCode(byte(row))
	r := newBitReader(data)
	copyTo := func(end int) {
		for r.pos < end {
			n := uint(min(end-r.pos, 32))
			w.write(r.read(n), n)
		}
	}
	for i := range slice.Macroblocks {
		mb := &slice.Macroblocks[i]
		// The first macroblock may begin behind the first column; there are
		// no skipped ones in an I picture, so the others follow directly.
		increment := 1
		if i == 0 {
			increment += mb.Column
		}
		size := addressIncrements[1].size
		if increment > 1 {
			escapes := (increment - 1) / maxAddressIncrement
			size = uint(escapes)*escapeAddressIncrement.size + addressIncrements[increment-escapes*maxAddressIncrement].size
		}
		copyTo(mb.Start + int(size))
		kind := typeIntraP
		if r.read(typeIntraI.size) != typeIntraI.bits {
			r.read(typeIntraQuantI.size - typeIntraI.size)
			kind = typeIntraQuantP
		}
		w.write(kind.bits, kind.size)
		copyTo(mb.End)
	}
	out = w.bytes()
	return
}

// renumber changes the temporal_reference of the pictures in payload, which
// holds complete headers, by offset.
func renumber(payload []byte, offset int) {
	for i := 0; i+startCodeSize+2 <= len(payload); i++ {
		next := bytes.Index(payload[i:], startCodePrefix)
		if next < 0 {
			return
		}
		if i += next; i+startCodeSize+2 > len(payload) || payload[i+len(startCodePrefix)] != codePicture {
			continue
		}
		field := payload[i+startCodeSize:]
		number := (int(field[0])<<2 | int(field[1])>>6) + offset
		number &= temporalReferenceMask
		field[0] = byte(number >> 2)
		field[1] = field[1]&0x3F | byte(number<<6)
	}
}
