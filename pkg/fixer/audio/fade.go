package audio

import (
	"io"

	"github.com/aethiopicuschan/aacsyntax"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

const (
	// fadeFrames is the number of copies of a frame that are used on each
	// side of a hole, about an eighth of a second at 48 kHz. Anything longer
	// would be heard as a buzz.
	fadeFrames = 6
	// fadeStart and fadeStep are the number of steps global_gain is lowered
	// by in the copy next to the original, and from each copy to the next.
	// A step is about 1.5 dB, so the copies are 3 dB to 33 dB quieter.
	fadeStart = 2
	fadeStep  = 4
	// gainBits is the size of global_gain.
	gainBits = 8
	// extensionSBR and extensionSBRCRC are the values of extension_type of a
	// fill element that holds spectral band replication data.
	extensionSBR    = 0xD
	extensionSBRCRC = 0xE
)

// Fade is a fixer that fills the place of damaged and lost audio frames with
// copies of the intact frames next to it, which get quieter with the
// distance from the original, and behaves like Silence beyond them.
type Fade struct{}

// Ensure Fade implements the StreamFixer interface
var _ types.StreamFixer = (*Fade)(nil)

// NewFade creates a new instance of Fade fixer.
func NewFade() *Fade {
	return &Fade{}
}

// Type returns the type of the fixer.
func (f *Fade) Type() types.Type {
	return types.TypeAudio
}

// Name returns the name of the fixer.
func (f *Fade) Name() string {
	return "fade"
}

// Description returns the description of the fixer.
func (f *Fade) Description() string {
	return "Fill the gap with copies of the frames around it that fade out and in, and conceal the middle of long losses like silence."
}

// Fix returns the input with the damage of its ADTS audio streams concealed.
// The first half of a hole is filled with copies of the frame in front of it
// and the second half with copies of the frame behind it, whose global_gain is
// lowered without encoding anything anew. What is further away from both
// than fadeFrames is replaced by silent frames as Silence does, and so is
// everything if the frames are not fit for it. Intact frames are never
// changed, and the same holds for a stream without damage as for Silence.
// Errors of the input surface when the output is read.
func (f *Fade) Fix(input io.Reader) (output io.Reader, err error) {
	output = conceal(input, methodFade)
	return
}

// Select returns the handler that conceals stream if it is an ADTS audio
// stream, and nil for any other stream, so that the fixer can share one pass
// over the transport stream with a video fixer.
func (f *Fade) Select(program ts.Program, stream ts.Stream) (handler ts.Handler) {
	handler = selectStream(stream, methodFade)
	return
}

// fade generates the frames for a hole from the frames next to it.
type fade struct {
	// front and back are the frames in front of and behind the hole, or nil
	// if they cannot be used.
	front, back []byte
}

// newFade prepares filling the hole between previous and next.
func (h *handler) newFade(previous frame, next frame) (f fade) {
	// Behind a change of the configuration a frame has another duration or
	// other channels, and the stream is to change only once.
	before, after := adtsHeader{fixed: previous.config.fixed}, adtsHeader{fixed: next.config.fixed}
	if before.sameStream(after) && fadeable(previous.data) {
		f.front = previous.data
	}
	if next.final {
		// Nothing follows but the end of the stream.
		return
	}
	if data := h.bytes(next.start, next.end); fadeable(data) {
		f.back = data
	}
	return
}

// usable reports whether any frame can be generated.
func (f fade) usable() (ok bool) {
	ok = f.front != nil || f.back != nil
	return
}

// frame returns the i-th of missing frames, counted from 1, or nil if it
// has to be silent.
func (f fade) frame(i int64, missing int64) (data []byte) {
	source, distance := f.front, i
	if behind := missing + 1 - i; f.back != nil && (source == nil || behind < distance) {
		source, distance = f.back, behind
	}
	if source == nil || distance > fadeFrames {
		return
	}
	data = append(data, source...)
	lowerGain(data, fadeStart+fadeStep*int(distance-1))
	return
}

// fadeable reports whether copies of an ADTS frame can be used to fill a
// hole. Its syntax and its CRC have to be understood. A frame with another
// window than the plain long one does not fit next to itself, and it is used
// where the sound changes abruptly, which must not be heard twice. The volume
// of a frame with spectral band replication data does not follow global_gain.
func fadeable(frame []byte) (ok bool) {
	var syntax aacsyntax.Frame
	if len(frame) == 0 || syntax.ParseADTS(frame) != nil || hasSBR(frame, syntax.Elements) {
		return
	}
	if !syntax.Header.ProtectionAbsent && frameCRC(frame, syntax.CRCRanges) != syntax.Header.CRC {
		return
	}
	for _, c := range syntax.Channels {
		if c.WindowSequence != aacsyntax.OnlyLong {
			return
		}
	}
	ok = true
	return
}

// lowerGain lowers global_gain of every channel of a fadeable ADTS frame by
// the given number of steps and updates the CRC.
//
// A channel that does not allow for so many steps is lowered as far as
// possible. That is the case for a channel that is silent anyway, which must
// not keep the others from being lowered, and for one with a band far below
// audibility.
func lowerGain(frame []byte, steps int) {
	var syntax aacsyntax.Frame
	if syntax.ParseADTS(frame) != nil {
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
	if !syntax.Header.ProtectionAbsent {
		crc := frameCRC(frame, syntax.CRCRanges)
		frame[adtsHeaderSize], frame[adtsHeaderSize+1] = byte(crc>>8), byte(crc)
	}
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
