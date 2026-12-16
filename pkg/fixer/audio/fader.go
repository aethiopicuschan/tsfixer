package audio

import (
	"github.com/aethiopicuschan/aacsyntax"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

const (
	// fadeFrames is the number of intact frames a fade extends over on each
	// side of a hole, about a third of a second at 48 kHz.
	fadeFrames = 16
	// fadeStep is the number of steps global_gain changes by from one frame to
	// the next. A step is about 1.5 dB, so a fade spans 48 dB. The overlapping
	// windows of neighboring frames only cancel their aliasing if both have
	// the same gain; what remains of it grows with the step.
	fadeStep = 2
	// gainBits is the size of global_gain.
	gainBits = 8
	// extensionSBR and extensionSBRCRC are the values of extension_type of a
	// fill element that holds spectral band replication data.
	extensionSBR    = 0xD
	extensionSBRCRC = 0xE
)

// fadeUnit is a unit whose outcome is decided but not written yet.
type fadeUnit struct {
	unit *ts.Unit
	// start and end delimit the bytes of the unit in the output.
	start, end int64
	// replaced tells that packets take the place of the unit.
	replaced bool
	packets  []ts.PES
	// changed tells that the volume of a frame in the unit was changed.
	changed bool
	// loss tells that a loss has to be marked behind the unit.
	loss bool
}

// fadeFrame is an intact frame whose volume is not settled yet.
type fadeFrame struct {
	// start is the offset of the frame in the output.
	start int64
	// reduction is the number of steps global_gain is to be lowered by.
	reduction int
}

// fader sits between a handler and the ts.Emitter. It holds back what the
// handler decided until no hole can follow close enough to fade out the
// frames in it, which are fadeFrames frames.
//
// It works on the elementary stream as it is written, in which every intact
// frame is contiguous, whatever happened to the PES packets it came in.
// Changing the volume does not change the size of anything.
type fader struct {
	// buf holds the elementary stream from offset base on.
	buf  []byte
	base int64
	// units lists the units that are not written yet.
	units []fadeUnit
	// frames lists the intact frames whose volume is not settled yet. They
	// all lie behind the last hole.
	frames []fadeFrame
	// settled is the number of frames at the start of frames whose volume is
	// settled, but not applied yet.
	settled int
	// distance is the number of intact frames since the last hole, up to
	// fadeFrames, which also stands for no hole at all.
	distance int
	// syntax is reused for every frame that is parsed.
	syntax aacsyntax.Frame
}

// newFader creates a fader.
func newFader() (f *fader) {
	f = &fader{distance: fadeFrames}
	return
}

// end returns the offset behind the last byte.
func (f *fader) end() (offset int64) {
	offset = f.base + int64(len(f.buf))
	return
}

// keep takes a unit that is kept as it is.
func (f *fader) keep(u *ts.Unit) {
	start := f.end()
	f.buf = append(f.buf, u.Payload...)
	f.units = append(f.units, fadeUnit{unit: u, start: start, end: f.end()})
}

// replace takes a unit that is replaced by packets.
func (f *fader) replace(u *ts.Unit, packets []ts.PES) {
	start := f.end()
	for _, p := range packets {
		f.buf = append(f.buf, p.Payload...)
	}
	f.units = append(f.units, fadeUnit{unit: u, start: start, end: f.end(), replaced: true, packets: packets})
}

// markLoss marks a loss behind the last unit.
func (f *fader) markLoss() {
	f.units[len(f.units)-1].loss = true
}

// mark takes note of the frames and the holes of a region that is about to be
// handed over.
func (f *fader) mark(r *region) {
	base, holes := f.end(), r.holes
	for _, m := range r.marks {
		if len(holes) > 0 && holes[0] <= m.offset {
			f.hole()
			holes = holes[1:]
		}
		if m.silent {
			f.hole()
		} else {
			f.frame(base + int64(m.offset))
		}
	}
	if len(holes) > 0 {
		f.hole()
	}
}

// frame takes note of an intact frame at offset start. Its bytes have to be
// handed over before the next call of emit.
func (f *fader) frame(start int64) {
	// The frame next to a hole is lowered the most.
	f.frames = append(f.frames, fadeFrame{start: start, reduction: fadeStep * (fadeFrames - f.distance)})
	f.distance = min(f.distance+1, fadeFrames)
	f.settled = max(f.settled, len(f.frames)-fadeFrames)
}

// hole takes note of a silence, or of missing frames, behind the last frame.
func (f *fader) hole() {
	for i := f.settled; i < len(f.frames); i++ {
		frame := &f.frames[i]
		frame.reduction = max(frame.reduction, fadeStep*(fadeFrames-(len(f.frames)-1-i)))
	}
	f.settled = len(f.frames)
	f.distance = 0
}

// emit writes the units in which the volume of every frame is settled, or
// all units if all is set.
func (f *fader) emit(e *ts.Emitter, all bool) (err error) {
	if all {
		f.settled = len(f.frames)
	}
	for _, frame := range f.frames[:f.settled] {
		f.lower(frame)
	}
	f.frames = append(f.frames[:0], f.frames[f.settled:]...)
	f.settled = 0
	limit := f.end()
	if len(f.frames) > 0 {
		limit = f.frames[0].start
	}
	n := 0
	for ; n < len(f.units) && f.units[n].end <= limit; n++ {
		if err = f.write(e, &f.units[n]); err != nil {
			return
		}
	}
	if n == 0 {
		return
	}
	f.units = append(f.units[:0], f.units[n:]...)
	keep := f.end()
	if len(f.units) > 0 {
		keep = f.units[0].start
	}
	f.buf = f.buf[keep-f.base:]
	f.base = keep
	return
}

// write passes a unit on to e.
func (f *fader) write(e *ts.Emitter, fu *fadeUnit) (err error) {
	data := f.buf[fu.start-f.base : fu.end-f.base]
	switch {
	case fu.replaced:
		for i := range fu.packets {
			p := &fu.packets[i]
			p.Payload, data = data[:len(p.Payload)], data[len(p.Payload):]
		}
		err = e.Replace(fu.unit, fu.packets...)
	case fu.changed:
		u := fu.unit
		err = e.Replace(u, ts.PES{RawHeader: u.RawHeader, RandomAccess: u.RandomAccess, Payload: data})
	default:
		err = e.Keep(fu.unit)
	}
	if fu.loss {
		e.MarkLoss()
	}
	return
}

// lower applies the reduction of a frame to the buffered bytes.
func (f *fader) lower(frame fadeFrame) {
	if frame.reduction == 0 {
		return
	}
	data := f.buf[frame.start-f.base:]
	header, ok := parseADTSHeader(data)
	if !ok || header.length > len(data) {
		// The stream was cut inside the frame.
		return
	}
	if !lowerGain(data[:header.length], frame.reduction, &f.syntax) {
		return
	}
	for i := range f.units {
		fu := &f.units[i]
		fu.changed = fu.changed || fu.start < frame.start+int64(header.length) && fu.end > frame.start
	}
}

// lowerGain lowers global_gain of every channel of an ADTS frame by the given
// number of steps and updates the CRC. ok is false if the frame was left
// alone, because it cannot be parsed, its CRC does not fit what was parsed,
// or it holds spectral band replication data, whose volume does not depend
// on global_gain.
//
// A channel that does not allow for so many steps is lowered as far as
// possible. That is the case for a channel that is silent anyway, which must
// not keep the others from being lowered, and for one with a band far below
// audibility, where it makes a difference only at the quiet end of a fade.
func lowerGain(frame []byte, steps int, syntax *aacsyntax.Frame) (ok bool) {
	if syntax.ParseADTS(frame) != nil || hasSBR(frame, syntax.Elements) {
		return
	}
	protected := !syntax.Header.ProtectionAbsent
	if protected && frameCRC(frame, syntax.CRCRanges) != syntax.Header.CRC {
		return
	}
	for _, c := range syntax.Channels {
		gain := int(c.GlobalGain) - min(steps, int(c.MaxReduction))
		shift := 16 - gainBits - c.GlobalGainPos&7
		i := c.GlobalGainPos >> 3
		mask, bits := 0xFF<<shift, gain<<shift
		frame[i] = frame[i]&^byte(mask>>8) | byte(bits>>8)
		frame[i+1] = frame[i+1]&^byte(mask) | byte(bits)
	}
	if protected {
		crc := frameCRC(frame, syntax.CRCRanges)
		frame[adtsHeaderSize], frame[adtsHeaderSize+1] = byte(crc>>8), byte(crc)
	}
	ok = true
	return
}

// frameCRC returns the CRC of an ADTS frame over the given ranges.
func frameCRC(frame []byte, ranges []aacsyntax.CRCRange) (crc uint16) {
	crc = 0xFFFF
	for _, r := range ranges {
		crc = crc16(crc, frame, r.Start, r.Bits)
		crc = crc16(crc, nil, 0, r.PaddedBits-r.Bits)
	}
	return
}

// hasSBR reports whether one of the fill elements of frame holds spectral
// band replication data.
func hasSBR(frame []byte, elements []aacsyntax.Element) (found bool) {
	for _, element := range elements {
		if element.Type != aacsyntax.FIL {
			continue
		}
		// id_syn_ele, count and, if count is 15, esc_count come first.
		payload := element.Start + 3 + 4
		if bitsAt(frame, element.Start+3, 4) == 15 {
			payload += 8
		}
		if element.End <= payload {
			continue
		}
		kind := bitsAt(frame, payload, 4)
		found = found || kind == extensionSBR || kind == extensionSBRCRC
	}
	return
}
