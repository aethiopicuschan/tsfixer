package video

import "github.com/aethiopicuschan/m2vsyntax"

// motionCodes lists the codes of the magnitudes 0 to 16 of motion_code (table
// B.10 of ISO/IEC 13818-2) without the sign bit that follows all but 0.
var motionCodes = [17]vlc{
	{0x1, 1}, {0x1, 2}, {0x1, 3}, {0x1, 4}, {0x3, 6}, {0x5, 7}, {0x4, 7}, {0x3, 7}, {0xB, 9},
	{0xA, 9}, {0x9, 9}, {0x11, 10}, {0x10, 10}, {0xF, 10}, {0xE, 10}, {0xD, 10}, {0xC, 10},
}

// maxFCode is the largest f_code that vectors can be coded with. A picture
// announces 15 for the vectors it does not use.
const maxFCode = 9

// typeInterpolatedB is macroblock_type "interpolated, not coded" of a B
// picture (table B.4).
var typeInterpolatedB = vlc{0x2, 2}

// prediction says how a macroblock without coefficients is predicted.
type prediction struct {
	// directions tells which reference pictures it is predicted from, with
	// the indices m2vsyntax.Forward and m2vsyntax.Backward. A prediction
	// from both is their mean. In a P picture it is the forward one alone.
	directions [2]bool
	// field makes it a field prediction, in which each field of the
	// macroblock has a vector of its own, instead of a frame prediction.
	field bool
	// vectors holds vector'[r][s] as in m2vsyntax.Macroblock. A frame
	// prediction only uses vectors[0].
	vectors [2][2]m2vsyntax.MotionVector
	// selects holds motion_vertical_field_select[r][s] of a field prediction.
	selects [2][2]uint8
}

// fit shortens the vectors such that the prediction of the macroblock at the
// given column (from 0) and row (from 1) lies within a picture of width by
// height macroblocks, as the standard demands.
func (p *prediction) fit(column int, row int, width int, height int) {
	// lines is the height of a macroblock in half lines of what the vectors
	// refer to.
	lines := 32
	if p.field {
		lines = 16
	}
	clamp := func(value int16, low int, high int) (out int16) {
		out = int16(min(max(int(value), low), high))
		return
	}
	for r := range p.vectors {
		for s := range p.vectors[r] {
			v := &p.vectors[r][s]
			v.X = clamp(v.X, -32*column, 32*(width-1-column))
			v.Y = clamp(v.Y, -lines*(row-1), lines*(height-row))
		}
	}
}

// predictedSlice describes a synthesized slice that covers one macroblock
// row of a frame picture with predictions and no coefficients.
type predictedSlice struct {
	// row is the 1-based macroblock row (slice_vertical_position).
	row int
	// codingType is pictureTypeP or pictureTypeB.
	codingType uint8
	// fCode and framePredFrameDCT are those of the picture. Every vector
	// that is not zero must be in the range of its f_code, and with
	// frame_pred_frame_dct there must be no field predictions.
	fCode             [2][2]uint8
	framePredFrameDCT bool
	// quantiserScaleCode is the quantiser_scale_code of the slice header
	// (1 to 31). Zero selects a default.
	quantiserScaleCode uint8
	// predictions holds one prediction for every macroblock of the row.
	predictions []prediction
}

// predictedWriter writes the macroblocks of a predictedSlice.
type predictedWriter struct {
	*bitWriter
	slice *predictedSlice
	// predictors holds the motion vector predictors PMV[r][s][t].
	predictors [2][2][2]int
}

// appendPredictedSlice appends the slice described by s, start code included,
// to dst. The limits of appendCopySlice for the picture apply.
func appendPredictedSlice(dst []byte, s predictedSlice) (out []byte) {
	w := &predictedWriter{bitWriter: newBitWriter(dst), slice: &s}
	w.sliceHeader(s.row, s.quantiserScaleCode)
	for i := range s.predictions {
		w.macroblock(&s.predictions[i])
	}
	out = w.bytes()
	return
}

// macroblock writes one macroblock right behind the previous one.
func (w *predictedWriter) macroblock(p *prediction) {
	w.write(addressIncrements[1].bits, addressIncrements[1].size)
	kind := typeForwardP
	if w.slice.codingType == pictureTypeB {
		switch p.directions {
		case [2]bool{true, true}:
			kind = typeInterpolatedB
		case [2]bool{false, true}:
			kind = typeBackwardB
		default:
			kind = typeForwardB
		}
	}
	w.write(kind.bits, kind.size)
	if !w.slice.framePredFrameDCT {
		// frame_motion_type: field-based or frame-based prediction.
		motionType := uint32(0x2)
		if p.field {
			motionType = 0x1
		}
		w.write(motionType, 2)
	}
	for s, used := range p.directions {
		if !used {
			continue
		}
		if !p.field {
			w.vector(0, s, p.vectors[0][s], false)
			w.predictors[1][s] = w.predictors[0][s]
			continue
		}
		for r := range 2 {
			w.write(uint32(p.selects[r][s]), 1)
			w.vector(r, s, p.vectors[r][s], true)
		}
	}
}

// vector writes motion_vector(r, s). The predictors count in lines of the
// frame, so for a vector of a field the vertical one is halved and doubled
// again (7.6.3.1 of ISO/IEC 13818-2).
func (w *predictedWriter) vector(r int, s int, v m2vsyntax.MotionVector, field bool) {
	predictor := &w.predictors[r][s]
	w.component(w.slice.fCode[s][0], int(v.X)-predictor[0])
	predictor[0] = int(v.X)
	if field {
		w.component(w.slice.fCode[s][1], int(v.Y)-predictor[1]>>1)
		predictor[1] = int(v.Y) * 2
		return
	}
	w.component(w.slice.fCode[s][1], int(v.Y)-predictor[1])
	predictor[1] = int(v.Y)
}

// component writes motion_code and motion_residual for the difference between
// a component of a vector and its predictor.
func (w *predictedWriter) component(fCode uint8, delta int) {
	size := uint(0)
	if fCode > 1 && fCode <= maxFCode {
		size = uint(fCode) - 1
	}
	// The decoder wraps the sum into the range of the f_code, so a
	// difference beyond it is written as the one that leads there.
	limit := 16 << size
	switch {
	case delta < -limit:
		delta += 2 * limit
	case delta >= limit:
		delta -= 2 * limit
	}
	if delta == 0 {
		w.write(motionCodes[0].bits, motionCodes[0].size)
		return
	}
	magnitude, sign := delta, uint32(0)
	if delta < 0 {
		magnitude, sign = -delta, 1
	}
	c := motionCodes[(magnitude-1)>>size+1]
	w.write(c.bits<<1|sign, c.size+1)
	w.write(uint32(magnitude-1), size)
}
