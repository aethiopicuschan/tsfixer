package video

import (
	"encoding/binary"
	"math/bits"
	"sync"
)

// The slice check of this file reads a slice the way a decoder does, but
// only as far as the syntax goes: every variable length code is recognized
// and stepped over, nothing is reconstructed. It follows 6.2.4 to 6.2.6 and
// the tables of annex B of ISO/IEC 13818-2 for the non-scalable profiles
// with 4:2:0 chrominance.

// Flags of macroblock_type (tables B.2 to B.4).
const (
	macroblockQuant uint8 = 1 << iota
	macroblockForward
	macroblockBackward
	macroblockPattern
	macroblockIntra
)

const (
	// lookupLengthBits is the number of low bits of a lookup entry that
	// hold the length of the code. The value is stored above them. An entry
	// of 0 marks a bit pattern that is no code.
	lookupLengthBits = 5
	// lookupLengthMask extracts the length of the code from a lookup entry.
	lookupLengthMask = 1<<lookupLengthBits - 1
	// escapeIncrement is the lookup value of macroblock_escape.
	escapeIncrement = 34
	// coefficientEnd and coefficientEscape are the lookup values of "End
	// of Block" and "Escape" in the DCT coefficient tables, which hold the
	// run of every other code.
	coefficientEnd    = 62
	coefficientEscape = 63
	// blockCoefficients is the number of coefficients of a block.
	blockCoefficients = 64
	// maxFCode is the largest f_code a motion vector can be coded with.
	maxFCode = 9
	// blocksPerMacroblock is block_count of the 4:2:0 format: four
	// luminance blocks followed by two chrominance blocks.
	blocksPerMacroblock = 6
	// luminanceBlocks is the number of luminance blocks of a macroblock.
	luminanceBlocks = 4
	// chromaFormat420 is chroma_format of the 4:2:0 format.
	chromaFormat420 = 1
)

// Sizes of the lookup windows in bits: the longest code of each table.
const (
	incrementWindow   = 11
	typeWindow        = 6
	motionWindow      = 11
	patternWindow     = 9
	luminanceWindow   = 9
	chrominanceWindow = 10
	coefficientWindow = 16
)

// code is one entry of a variable length code table: the lowest size bits
// of bits stand for value.
type code struct {
	bits  uint32
	size  uint
	value uint16
}

// macroblockTypesI is table B.2: macroblock_type in I pictures.
var macroblockTypesI = []code{
	{0x1, 1, uint16(macroblockIntra)},
	{0x1, 2, uint16(macroblockIntra | macroblockQuant)},
}

// macroblockTypesP is table B.3: macroblock_type in P pictures.
var macroblockTypesP = []code{
	{0x1, 1, uint16(macroblockForward | macroblockPattern)},
	{0x1, 2, uint16(macroblockPattern)},
	{0x1, 3, uint16(macroblockForward)},
	{0x3, 5, uint16(macroblockIntra)},
	{0x2, 5, uint16(macroblockQuant | macroblockForward | macroblockPattern)},
	{0x1, 5, uint16(macroblockQuant | macroblockPattern)},
	{0x1, 6, uint16(macroblockQuant | macroblockIntra)},
}

// macroblockTypesB is table B.4: macroblock_type in B pictures.
var macroblockTypesB = []code{
	{0x2, 2, uint16(macroblockForward | macroblockBackward)},
	{0x3, 2, uint16(macroblockForward | macroblockBackward | macroblockPattern)},
	{0x2, 3, uint16(macroblockBackward)},
	{0x3, 3, uint16(macroblockBackward | macroblockPattern)},
	{0x2, 4, uint16(macroblockForward)},
	{0x3, 4, uint16(macroblockForward | macroblockPattern)},
	{0x3, 5, uint16(macroblockIntra)},
	{0x2, 5, uint16(macroblockQuant | macroblockForward | macroblockBackward | macroblockPattern)},
	{0x3, 6, uint16(macroblockQuant | macroblockForward | macroblockPattern)},
	{0x2, 6, uint16(macroblockQuant | macroblockBackward | macroblockPattern)},
	{0x1, 6, uint16(macroblockQuant | macroblockIntra)},
}

// motionCodes is table B.10 without the sign bit: the codes of the
// magnitudes 0 to 16 of motion_code. Every magnitude but 0 is followed by a
// sign bit.
var motionCodes = [17]vlc{
	{0x1, 1}, {0x1, 2}, {0x1, 3}, {0x1, 4}, {0x3, 6}, {0x5, 7}, {0x4, 7}, {0x3, 7}, {0xB, 9},
	{0xA, 9}, {0x9, 9}, {0x11, 10}, {0x10, 10}, {0xF, 10}, {0xE, 10}, {0xD, 10}, {0xC, 10},
}

// codedBlockPatterns is table B.9: the code of every coded_block_pattern
// from 0 to 63. The pattern 0 does not exist in the 4:2:0 format.
var codedBlockPatterns = [64]vlc{
	{0x1, 9}, {0xB, 5}, {0x9, 5}, {0xD, 6}, {0xD, 4}, {0x17, 7}, {0x13, 7}, {0x1F, 8},
	{0xC, 4}, {0x16, 7}, {0x12, 7}, {0x1E, 8}, {0x13, 5}, {0x1B, 8}, {0x17, 8}, {0x13, 8},
	{0xB, 4}, {0x15, 7}, {0x11, 7}, {0x1D, 8}, {0x11, 5}, {0x19, 8}, {0x15, 8}, {0x11, 8},
	{0xF, 6}, {0xF, 8}, {0xD, 8}, {0x3, 9}, {0xF, 5}, {0xB, 8}, {0x7, 8}, {0x7, 9},
	{0xA, 4}, {0x14, 7}, {0x10, 7}, {0x1C, 8}, {0xE, 6}, {0xE, 8}, {0xC, 8}, {0x2, 9},
	{0x10, 5}, {0x18, 8}, {0x14, 8}, {0x10, 8}, {0xE, 5}, {0xA, 8}, {0x6, 8}, {0x6, 9},
	{0x12, 5}, {0x1A, 8}, {0x16, 8}, {0x12, 8}, {0xD, 5}, {0x9, 8}, {0x5, 8}, {0x5, 9},
	{0xC, 5}, {0x8, 8}, {0x4, 8}, {0x4, 9}, {0x7, 3}, {0xA, 5}, {0x8, 5}, {0xC, 6},
}

// luminanceSizes is table B.12: the code of every dct_dc_size_luminance
// from 0 to 11.
var luminanceSizes = [12]vlc{
	{0x4, 3}, {0x0, 2}, {0x1, 2}, {0x5, 3}, {0x6, 3}, {0xE, 4},
	{0x1E, 5}, {0x3E, 6}, {0x7E, 7}, {0xFE, 8}, {0x1FE, 9}, {0x1FF, 9},
}

// chrominanceSizes is table B.13: the code of every dct_dc_size_chrominance
// from 0 to 11.
var chrominanceSizes = [12]vlc{
	{0x0, 2}, {0x1, 2}, {0x2, 2}, {0x6, 3}, {0xE, 4}, {0x1E, 5},
	{0x3E, 6}, {0x7E, 7}, {0xFE, 8}, {0x1FE, 9}, {0x3FE, 10}, {0x3FF, 10},
}

// coefficient is one run and level code of a DCT coefficient table, without
// its sign bit. Only the run matters to the syntax.
type coefficient struct {
	bits uint32
	size uint
	run  uint16
}

// coefficientsZero is table B.14 (DCT coefficients table zero) as it reads
// behind the first coefficient of a block: "End of Block" is 10 and the
// coefficient with run 0 and level 1 is 11. As the first coefficient of a
// block that is not intra coded that one is a plain 1, which blockSyntax
// handles itself.
var coefficientsZero = []coefficient{
	{0x2, 2, coefficientEnd}, {0x1, 6, coefficientEscape},
	// Run 0, levels 1 to 40.
	{0x3, 2, 0}, {0x4, 4, 0}, {0x5, 5, 0}, {0x6, 7, 0}, {0x26, 8, 0}, {0x21, 8, 0}, {0xA, 10, 0},
	{0x1D, 12, 0}, {0x18, 12, 0}, {0x13, 12, 0}, {0x10, 12, 0},
	{0x1A, 13, 0}, {0x19, 13, 0}, {0x18, 13, 0}, {0x17, 13, 0},
	{0x1F, 14, 0}, {0x1E, 14, 0}, {0x1D, 14, 0}, {0x1C, 14, 0}, {0x1B, 14, 0}, {0x1A, 14, 0},
	{0x19, 14, 0}, {0x18, 14, 0}, {0x17, 14, 0}, {0x16, 14, 0}, {0x15, 14, 0}, {0x14, 14, 0},
	{0x13, 14, 0}, {0x12, 14, 0}, {0x11, 14, 0}, {0x10, 14, 0},
	{0x18, 15, 0}, {0x17, 15, 0}, {0x16, 15, 0}, {0x15, 15, 0}, {0x14, 15, 0}, {0x13, 15, 0},
	{0x12, 15, 0}, {0x11, 15, 0}, {0x10, 15, 0},
	// Run 1, levels 1 to 18.
	{0x3, 3, 1}, {0x6, 6, 1}, {0x25, 8, 1}, {0xC, 10, 1}, {0x1B, 12, 1}, {0x16, 13, 1}, {0x15, 13, 1},
	{0x1F, 15, 1}, {0x1E, 15, 1}, {0x1D, 15, 1}, {0x1C, 15, 1}, {0x1B, 15, 1}, {0x1A, 15, 1}, {0x19, 15, 1},
	{0x13, 16, 1}, {0x12, 16, 1}, {0x11, 16, 1}, {0x10, 16, 1},
	// Runs 2 to 16, levels from 1 on.
	{0x5, 4, 2}, {0x4, 7, 2}, {0xB, 10, 2}, {0x14, 12, 2}, {0x14, 13, 2},
	{0x7, 5, 3}, {0x24, 8, 3}, {0x1C, 12, 3}, {0x13, 13, 3},
	{0x6, 5, 4}, {0xF, 10, 4}, {0x12, 12, 4},
	{0x7, 6, 5}, {0x9, 10, 5}, {0x12, 13, 5},
	{0x5, 6, 6}, {0x1E, 12, 6}, {0x14, 16, 6},
	{0x4, 6, 7}, {0x15, 12, 7},
	{0x7, 7, 8}, {0x11, 12, 8},
	{0x5, 7, 9}, {0x11, 13, 9},
	{0x27, 8, 10}, {0x10, 13, 10},
	{0x23, 8, 11}, {0x1A, 16, 11},
	{0x22, 8, 12}, {0x19, 16, 12},
	{0x20, 8, 13}, {0x18, 16, 13},
	{0xE, 10, 14}, {0x17, 16, 14},
	{0xD, 10, 15}, {0x16, 16, 15},
	{0x8, 10, 16}, {0x15, 16, 16},
	// Runs 17 to 31, level 1.
	{0x1F, 12, 17}, {0x1A, 12, 18}, {0x19, 12, 19}, {0x17, 12, 20}, {0x16, 12, 21},
	{0x1F, 13, 22}, {0x1E, 13, 23}, {0x1D, 13, 24}, {0x1C, 13, 25}, {0x1B, 13, 26},
	{0x1F, 16, 27}, {0x1E, 16, 28}, {0x1D, 16, 29}, {0x1C, 16, 30}, {0x1B, 16, 31},
}

// coefficientsOne is table B.15 (DCT coefficients table one), which intra
// coded blocks use when intra_vlc_format is set.
var coefficientsOne = []coefficient{
	{0x6, 4, coefficientEnd}, {0x1, 6, coefficientEscape},
	// Run 0, levels 1 to 40.
	{0x2, 2, 0}, {0x6, 3, 0}, {0x7, 4, 0}, {0x1C, 5, 0}, {0x1D, 5, 0}, {0x5, 6, 0}, {0x4, 6, 0},
	{0x7B, 7, 0}, {0x7C, 7, 0}, {0x23, 8, 0}, {0x22, 8, 0}, {0xFA, 8, 0}, {0xFB, 8, 0}, {0xFE, 8, 0}, {0xFF, 8, 0},
	{0x1F, 14, 0}, {0x1E, 14, 0}, {0x1D, 14, 0}, {0x1C, 14, 0}, {0x1B, 14, 0}, {0x1A, 14, 0},
	{0x19, 14, 0}, {0x18, 14, 0}, {0x17, 14, 0}, {0x16, 14, 0}, {0x15, 14, 0}, {0x14, 14, 0},
	{0x13, 14, 0}, {0x12, 14, 0}, {0x11, 14, 0}, {0x10, 14, 0},
	{0x18, 15, 0}, {0x17, 15, 0}, {0x16, 15, 0}, {0x15, 15, 0}, {0x14, 15, 0}, {0x13, 15, 0},
	{0x12, 15, 0}, {0x11, 15, 0}, {0x10, 15, 0},
	// Run 1, levels 1 to 18.
	{0x2, 3, 1}, {0x6, 5, 1}, {0x79, 7, 1}, {0x27, 8, 1}, {0x20, 8, 1}, {0x16, 13, 1}, {0x15, 13, 1},
	{0x1F, 15, 1}, {0x1E, 15, 1}, {0x1D, 15, 1}, {0x1C, 15, 1}, {0x1B, 15, 1}, {0x1A, 15, 1}, {0x19, 15, 1},
	{0x13, 16, 1}, {0x12, 16, 1}, {0x11, 16, 1}, {0x10, 16, 1},
	// Runs 2 to 16, levels from 1 on.
	{0x5, 5, 2}, {0x7, 7, 2}, {0xFC, 8, 2}, {0xC, 10, 2}, {0x14, 13, 2},
	{0x7, 5, 3}, {0x26, 8, 3}, {0x1C, 12, 3}, {0x13, 13, 3},
	{0x6, 6, 4}, {0xFD, 8, 4}, {0x12, 12, 4},
	{0x7, 6, 5}, {0x4, 9, 5}, {0x12, 13, 5},
	{0x6, 7, 6}, {0x1E, 12, 6}, {0x14, 16, 6},
	{0x4, 7, 7}, {0x15, 12, 7},
	{0x5, 7, 8}, {0x11, 12, 8},
	{0x78, 7, 9}, {0x11, 13, 9},
	{0x7A, 7, 10}, {0x10, 13, 10},
	{0x21, 8, 11}, {0x1A, 16, 11},
	{0x25, 8, 12}, {0x19, 16, 12},
	{0x24, 8, 13}, {0x18, 16, 13},
	{0x5, 9, 14}, {0x17, 16, 14},
	{0x7, 9, 15}, {0x16, 16, 15},
	{0xD, 10, 16}, {0x15, 16, 16},
	// Runs 17 to 31, level 1.
	{0x1F, 12, 17}, {0x1A, 12, 18}, {0x19, 12, 19}, {0x17, 12, 20}, {0x16, 12, 21},
	{0x1F, 13, 22}, {0x1E, 13, 23}, {0x1D, 13, 24}, {0x1C, 13, 25}, {0x1B, 13, 26},
	{0x1F, 16, 27}, {0x1E, 16, 28}, {0x1D, 16, 29}, {0x1C, 16, 30}, {0x1B, 16, 31},
}

// lookups holds the tables of annex B expanded for decoding: each is
// indexed by the next bits of the stream (as many as its longest code has)
// and yields the length of the code that begins there in the low
// lookupLengthBits bits and its value above them, or 0 if no code does.
type lookups struct {
	increments   [1 << incrementWindow]uint16
	types        [pictureTypeB + 1][1 << typeWindow]uint16
	motion       [1 << motionWindow]uint16
	patterns     [1 << patternWindow]uint16
	luminance    [1 << luminanceWindow]uint16
	chrominance  [1 << chrominanceWindow]uint16
	coefficients [2][1 << coefficientWindow]uint16
}

// lookupTables returns the expanded tables, which are built on first use.
var lookupTables = sync.OnceValue(func() (l *lookups) {
	l = &lookups{}
	for value := 1; value <= maxAddressIncrement; value++ {
		c := addressIncrements[value]
		expand(l.increments[:], incrementWindow, c.bits, c.size, uint16(value))
	}
	expand(l.increments[:], incrementWindow, escapeAddressIncrement.bits, escapeAddressIncrement.size, escapeIncrement)
	for codingType, table := range map[uint8][]code{
		pictureTypeI: macroblockTypesI,
		pictureTypeP: macroblockTypesP,
		pictureTypeB: macroblockTypesB,
	} {
		for _, c := range table {
			expand(l.types[codingType][:], typeWindow, c.bits, c.size, c.value)
		}
	}
	for magnitude, c := range motionCodes {
		if magnitude == 0 {
			expand(l.motion[:], motionWindow, c.bits, c.size, 0)
			continue
		}
		// Both signs: the value only tells that a residual may follow.
		expand(l.motion[:], motionWindow, c.bits<<1, c.size+1, 1)
		expand(l.motion[:], motionWindow, c.bits<<1|1, c.size+1, 1)
	}
	for pattern, c := range codedBlockPatterns {
		expand(l.patterns[:], patternWindow, c.bits, c.size, uint16(pattern))
	}
	for size, c := range luminanceSizes {
		expand(l.luminance[:], luminanceWindow, c.bits, c.size, uint16(size))
	}
	for size, c := range chrominanceSizes {
		expand(l.chrominance[:], chrominanceWindow, c.bits, c.size, uint16(size))
	}
	for index, table := range [][]coefficient{coefficientsZero, coefficientsOne} {
		for _, c := range table {
			expand(l.coefficients[index][:], coefficientWindow, c.bits, c.size, c.run)
		}
	}
	return
})

// expand enters a code of size bits into a lookup table that is indexed by
// window bits: every index that begins with the code gets its entry.
func expand(table []uint16, window uint, bits uint32, size uint, value uint16) {
	first := bits << (window - size)
	for i := range uint32(1) << (window - size) {
		table[first+i] = value<<lookupLengthBits | uint16(size)
	}
}

// sliceSyntax is what the syntax of a slice depends on: the fields of the
// headers of its picture that decide which codes it holds.
type sliceSyntax struct {
	// codingType is picture_coding_type.
	codingType uint8
	// fCode is f_code[s][t] of the picture_coding_extension.
	fCode [2][2]uint8
	// framePredFrameDCT is frame_pred_frame_dct.
	framePredFrameDCT bool
	// concealmentMotionVectors is concealment_motion_vectors.
	concealmentMotionVectors bool
	// intraVLCFormat is intra_vlc_format.
	intraVLCFormat bool
	// mbWidth is the number of macroblocks in a row.
	mbWidth int
}

// syntaxReader reads the bits of a slice. Bits behind the end read as zero.
type syntaxReader struct {
	data []byte
	// pos is the position of the next bit.
	pos int
}

// peek returns the next n bits (n at most 32) without consuming them.
func (r *syntaxReader) peek(n uint) (value uint32) {
	index := r.pos >> 3
	var window uint64
	if index+8 <= len(r.data) {
		window = binary.BigEndian.Uint64(r.data[index:])
	} else {
		var tail [8]byte
		if index < len(r.data) {
			copy(tail[:], r.data[index:])
		}
		window = binary.BigEndian.Uint64(tail[:])
	}
	value = uint32(window << (r.pos & 7) >> (64 - n))
	return
}

// take returns the next n bits (n at most 32) and consumes them.
func (r *syntaxReader) take(n uint) (value uint32) {
	value = r.peek(n)
	r.pos += int(n)
	return
}

// skip consumes the next n bits.
func (r *syntaxReader) skip(n uint) {
	r.pos += int(n)
}

// lookup reads one code through a lookup table that is indexed by window
// bits. ok is false if no code begins at the position.
func (r *syntaxReader) lookup(table []uint16, window uint) (value uint16, ok bool) {
	entry := table[r.peek(window)]
	r.pos += int(entry & lookupLengthMask)
	value = entry >> lookupLengthBits
	ok = entry != 0
	return
}

// check reads the slice whose bytes behind the start code are data and
// reports whether it is a complete, well-formed slice of a frame picture
// with the headers s. first and last are the columns of its first and its
// last macroblock.
//
// A slice passes if every code of it is one of its table, no block has more
// than 64 coefficients, no macroblock lies behind the end of the row, an I
// picture skips no macroblock, and the last macroblock ends exactly where
// the zero bits in front of the next start code begin. Data that was cut
// and joined with other data inside the slice hardly ever passes all of
// this: the variable length codes fall out of step at the cut.
func (s *sliceSyntax) check(data []byte) (first int, last int, ok bool) {
	// lastOne is the position of the last bit that is set. A slice ends
	// with its last macroblock; only zero bits may follow.
	end := len(data)
	for end > 0 && data[end-1] == 0 {
		end--
	}
	if end == 0 {
		return
	}
	lastOne := end*8 - 1 - bits.TrailingZeros8(data[end-1])
	tables := lookupTables()
	r := &syntaxReader{data: data}
	if r.take(5) == 0 {
		// quantiser_scale_code 0 is forbidden.
		return
	}
	if r.take(1) == 1 {
		// intra_slice_flag: intra_slice and reserved_bits follow, then any
		// number of extra_information_slice bytes.
		r.skip(8)
		for r.take(1) == 1 {
			r.skip(8)
		}
	}
	column := -1
	for {
		increment := 0
		for {
			value, found := r.lookup(tables.increments[:], incrementWindow)
			if !found {
				return
			}
			if value != escapeIncrement {
				increment += int(value)
				break
			}
			increment += maxAddressIncrement
		}
		switch {
		case column < 0:
			column = increment - 1
			first = column
		case s.codingType == pictureTypeI && increment != 1:
			// An I picture has no skipped macroblocks.
			return
		default:
			column += increment
		}
		if column >= s.mbWidth || !s.macroblock(r, tables) || r.pos > len(data)*8 {
			return
		}
		if r.pos > lastOne {
			break
		}
	}
	last = column
	ok = true
	return
}

// macroblock reads one macroblock from its macroblock_type on.
func (s *sliceSyntax) macroblock(r *syntaxReader, tables *lookups) (ok bool) {
	value, found := r.lookup(tables.types[s.codingType][:], typeWindow)
	if !found {
		return
	}
	kind := uint8(value)
	intra := kind&macroblockIntra != 0
	// The prediction of a frame picture is frame based unless
	// frame_motion_type says otherwise: one vector for each direction.
	vectors, fieldFormat, dualPrime := 1, false, false
	if kind&(macroblockForward|macroblockBackward) != 0 && !s.framePredFrameDCT {
		switch r.take(2) {
		case 1:
			vectors, fieldFormat = 2, true
		case 2:
		case 3:
			fieldFormat, dualPrime = true, true
		default:
			return
		}
	}
	if !s.framePredFrameDCT && kind&(macroblockIntra|macroblockPattern) != 0 {
		r.skip(1) // dct_type
	}
	if kind&macroblockQuant != 0 && r.take(5) == 0 {
		return
	}
	if kind&macroblockForward != 0 || (intra && s.concealmentMotionVectors) {
		if !s.motionVectors(r, tables, 0, vectors, fieldFormat, dualPrime) {
			return
		}
	}
	if kind&macroblockBackward != 0 && !s.motionVectors(r, tables, 1, vectors, fieldFormat, dualPrime) {
		return
	}
	if intra && s.concealmentMotionVectors && r.take(1) != 1 {
		// marker_bit
		return
	}
	pattern := uint16(0)
	switch {
	case intra:
		pattern = 1<<blocksPerMacroblock - 1
	case kind&macroblockPattern != 0:
		if pattern, found = r.lookup(tables.patterns[:], patternWindow); !found || pattern == 0 {
			return
		}
	}
	for block := range blocksPerMacroblock {
		if pattern&(1<<(blocksPerMacroblock-1-block)) == 0 {
			continue
		}
		if !s.block(r, tables, intra, block < luminanceBlocks) {
			return
		}
	}
	ok = true
	return
}

// motionVectors reads motion_vectors(direction).
func (s *sliceSyntax) motionVectors(r *syntaxReader, tables *lookups, direction int, vectors int, fieldFormat bool, dualPrime bool) (ok bool) {
	for range vectors {
		if vectors == 2 || (fieldFormat && !dualPrime) {
			r.skip(1) // motion_vertical_field_select
		}
		for component := range 2 {
			value, found := r.lookup(tables.motion[:], motionWindow)
			if !found {
				return
			}
			if fCode := s.fCode[direction][component]; value != 0 && fCode != 1 {
				if fCode == 0 || fCode > maxFCode {
					return
				}
				r.skip(uint(fCode) - 1) // motion_residual
			}
			if dualPrime && r.take(1) == 1 {
				r.skip(1) // dmvector: 10 or 11
			}
		}
	}
	ok = true
	return
}

// block reads one coded block.
func (s *sliceSyntax) block(r *syntaxReader, tables *lookups, intra bool, luminance bool) (ok bool) {
	table := &tables.coefficients[0]
	// count is the number of coefficients the block holds so far, the
	// zeros of the runs included.
	count := 1
	switch {
	case intra:
		sizes, window := tables.chrominance[:], uint(chrominanceWindow)
		if luminance {
			sizes, window = tables.luminance[:], luminanceWindow
		}
		size, found := r.lookup(sizes, window)
		if !found {
			return
		}
		r.skip(uint(size)) // dct_dc_differential
		if s.intraVLCFormat {
			table = &tables.coefficients[1]
		}
	case r.peek(1) == 1:
		// The first coefficient: 1 and a sign bit stand for run 0, level 1.
		r.skip(2)
	default:
		run, found := r.lookup(table[:], coefficientWindow)
		if !found {
			return
		}
		if run == coefficientEscape {
			run = uint16(r.take(6))
			r.skip(12) // level
		} else {
			r.skip(1) // sign
		}
		count = int(run) + 1
	}
	for {
		run, found := r.lookup(table[:], coefficientWindow)
		switch {
		case !found:
			return
		case run == coefficientEnd:
			ok = true
			return
		case run == coefficientEscape:
			run = uint16(r.take(6))
			r.skip(12) // level
		default:
			r.skip(1) // sign
		}
		if count += int(run) + 1; count > blockCoefficients {
			return
		}
	}
}
