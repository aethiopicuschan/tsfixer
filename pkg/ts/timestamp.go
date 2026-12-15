package ts

const (
	// timestampModulo is the wrap-around point of a 33-bit time stamp.
	timestampModulo = int64(1) << 33
	// pcrModulo is the wrap-around point of a PCR in 27 MHz units.
	pcrModulo = timestampModulo * 300
)

// Timestamp is a 33-bit PTS or DTS value in 90 kHz units. NoTimestamp means absent.
type Timestamp int64

// NoTimestamp is the value of an absent Timestamp.
const NoTimestamp Timestamp = -1

// Valid reports whether t holds a value.
func (t Timestamp) Valid() (ok bool) {
	ok = t >= 0
	return
}

// Add returns t advanced by d ticks, wrapping at 2^33. d may be negative.
func (t Timestamp) Add(d int64) (sum Timestamp) {
	sum = Timestamp(wrap(int64(t)+d%timestampModulo, timestampModulo))
	return
}

// Sub returns the signed distance t-o in ticks, taking the 33-bit wrap into
// account. The result lies in [-2^32, 2^32).
func (t Timestamp) Sub(o Timestamp) (d int64) {
	d = distance(int64(t)-int64(o), timestampModulo)
	return
}

// PCR is a program clock reference in 27 MHz units (base*300 + extension).
// NoPCR means unknown.
type PCR int64

// NoPCR is the value of an unknown PCR.
const NoPCR PCR = -1

// Valid reports whether p holds a value.
func (p PCR) Valid() (ok bool) {
	ok = p >= 0
	return
}

// Sub returns the signed distance p-o in 27 MHz ticks, wrap aware.
func (p PCR) Sub(o PCR) (d int64) {
	d = distance(int64(p)-int64(o), pcrModulo)
	return
}

// wrap reduces v into [0, modulo).
func wrap(v int64, modulo int64) (r int64) {
	r = v % modulo
	if r < 0 {
		r += modulo
	}
	return
}

// distance reduces v into [-modulo/2, modulo/2).
func distance(v int64, modulo int64) (d int64) {
	d = wrap(v, modulo)
	if d >= modulo/2 {
		d -= modulo
	}
	return
}
