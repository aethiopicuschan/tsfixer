package video

// bitWriter appends big-endian bit fields to a byte slice, the way MPEG-2
// video writes its syntax elements.
type bitWriter struct {
	// buf receives the whole bytes written so far.
	buf []byte
	// acc holds the bits that do not fill a byte yet, right aligned.
	acc uint64
	// n is the number of valid bits in acc (always less than 8 between calls).
	n uint
}

// newBitWriter creates a bitWriter that appends to dst, which must end on a
// byte boundary of the elementary stream.
func newBitWriter(dst []byte) (w *bitWriter) {
	w = &bitWriter{buf: dst}
	return
}

// write appends the lowest n bits of value, most significant bit first.
// n must not exceed 32.
func (w *bitWriter) write(value uint32, n uint) {
	w.acc = w.acc<<n | uint64(value)&(1<<n-1)
	w.n += n
	for w.n >= 8 {
		w.n -= 8
		w.buf = append(w.buf, byte(w.acc>>w.n))
	}
}

// flag appends a single bit.
func (w *bitWriter) flag(set bool) {
	if set {
		w.write(1, 1)
		return
	}
	w.write(0, 1)
}

// startCode byte-aligns the stream and appends the start code prefix
// followed by code.
func (w *bitWriter) startCode(code byte) {
	w.align()
	w.buf = append(w.buf, 0x00, 0x00, 0x01, code)
}

// align pads with zero bits up to the next byte boundary, which is what
// next_start_code() of ISO/IEC 13818-2 asks for.
func (w *bitWriter) align() {
	if w.n > 0 {
		w.write(0, 8-w.n)
	}
}

// bytes byte-aligns the stream and returns everything written so far,
// including the bytes the writer was created with.
func (w *bitWriter) bytes() (out []byte) {
	w.align()
	out = w.buf
	return
}

// bitReader reads big-endian bit fields from a byte slice. Reading past the
// end yields zero bits and sets overrun instead of failing, so that a parser
// can check once at its end.
type bitReader struct {
	data []byte
	// pos is the position of the next bit, counted from the start of data.
	pos int
	// overrun reports that more bits were read than data holds.
	overrun bool
}

// newBitReader creates a bitReader positioned at the first bit of data.
func newBitReader(data []byte) (r *bitReader) {
	r = &bitReader{data: data}
	return
}

// read returns the next n bits (n at most 32), most significant bit first.
func (r *bitReader) read(n uint) (value uint32) {
	for range n {
		value <<= 1
		index := r.pos >> 3
		if index >= len(r.data) {
			r.overrun = true
		} else if r.data[index]&(0x80>>(r.pos&7)) != 0 {
			value |= 1
		}
		r.pos++
	}
	return
}

// flag returns the next bit as a boolean.
func (r *bitReader) flag() (set bool) {
	set = r.read(1) != 0
	return
}

// consumed returns the number of bytes that were touched so far, the last
// one possibly only in part.
func (r *bitReader) consumed() (n int) {
	n = (r.pos + 7) >> 3
	return
}
