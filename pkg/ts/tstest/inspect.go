package tstest

import (
	"bytes"
	"io"
	"slices"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

// KeepAll is a ts.Handler that keeps every unit unchanged and records it.
type KeepAll struct {
	// Units lists the units received so far.
	Units []*ts.Unit
	// Flushes lists the reasons of the Flush calls received so far.
	Flushes []ts.FlushReason
}

// Unit records u and keeps it.
func (k *KeepAll) Unit(u *ts.Unit, e *ts.Emitter) (err error) {
	k.Units = append(k.Units, u)
	err = e.Keep(u)
	return
}

// Flush records reason.
func (k *KeepAll) Flush(e *ts.Emitter, reason ts.FlushReason) (err error) {
	k.Flushes = append(k.Flushes, reason)
	return
}

// PacketsOf returns the indices of all packets with the given PID.
func PacketsOf(data []byte, pid uint16) (indices []int) {
	for i, p := range Split(data) {
		if ts.ParsePacket(p).PID == pid {
			indices = append(indices, i)
		}
	}
	return
}

// WithoutPID returns data without null packets and packets of the given PIDs;
// used to assert that all other PIDs pass through unchanged and in order.
func WithoutPID(data []byte, pids ...uint16) (out []byte) {
	out = []byte{}
	for _, p := range Split(data) {
		pid := ts.ParsePacket(p).PID
		if pid != ts.PIDNull && !slices.Contains(pids, pid) {
			out = append(out, p...)
		}
	}
	return
}

// demux runs a keep-everything ts.Transformer over data and returns the
// units of every stream that match accepts, per PID.
func demux(data []byte, match func(stream ts.Stream) bool) (units map[uint16][]*ts.Unit, err error) {
	handlers := map[uint16]*KeepAll{}
	transformer := ts.NewTransformer(bytes.NewReader(data), ts.Config{
		Select: func(program ts.Program, stream ts.Stream) (handler ts.Handler) {
			if !match(stream) {
				return
			}
			if handlers[stream.PID] == nil {
				handlers[stream.PID] = &KeepAll{}
			}
			handler = handlers[stream.PID]
			return
		},
	})
	_, err = io.Copy(io.Discard, transformer)
	units = map[uint16][]*ts.Unit{}
	for pid, handler := range handlers {
		units[pid] = handler.Units
	}
	return
}

// Demux runs a keep-everything ts.Transformer over data and returns every
// unit of the streams with the given stream_type, per PID. It works on
// damaged streams too; the units then carry their gaps.
func Demux(data []byte, streamType uint8) (units map[uint16][]*ts.Unit, err error) {
	units, err = demux(data, func(stream ts.Stream) bool { return stream.Type == streamType })
	return
}

// UnitsOf is like Demux for a single PID, whatever its stream_type. The PID
// must be listed in a PMT of the stream.
func UnitsOf(data []byte, pid uint16) (units []*ts.Unit, err error) {
	all, err := demux(data, func(stream ts.Stream) bool { return stream.PID == pid })
	units = all[pid]
	return
}

// ES returns the concatenated elementary stream payload of pid (PES headers removed).
func ES(data []byte, pid uint16) (es []byte, err error) {
	units, err := UnitsOf(data, pid)
	for _, u := range units {
		es = append(es, u.Payload...)
	}
	return
}

// PESOf returns every PES packet of pid in order, ready to be compared or re-emitted.
func PESOf(data []byte, pid uint16) (pes []ts.PES, err error) {
	units, err := UnitsOf(data, pid)
	for _, u := range units {
		pes = append(pes, ts.PES{Header: u.Header, RawHeader: u.RawHeader, Payload: u.Payload, RandomAccess: u.RandomAccess, Continuation: u.Continuation})
	}
	return
}

// Span describes the elementary stream bytes carried by one packet.
type Span struct {
	// Packet is the index of the packet in the stream.
	Packet int
	// PES is the number of the PES packet on its PID, counting from 0.
	PES int
	// Offset is the offset of the first elementary stream byte of the packet
	// within the payload of its PES packet.
	Offset int
	// Len is the number of elementary stream bytes in the packet.
	Len int
	// Header reports that the packet carries bytes of the PES header.
	Header bool
}

// Spans maps the packets of pid to the elementary stream bytes they carry.
// The stream must be undamaged on that PID; packets before the first PES
// start and packets without payload are not listed.
func Spans(data []byte, pid uint16) (spans []Span) {
	type part struct {
		index int
		size  int
	}
	var parts []part
	var buf []byte
	number := -1
	flush := func() {
		if len(parts) == 0 {
			return
		}
		_, headerLen, _, err := ts.ParsePESHeader(buf)
		if err != nil {
			panic("tstest: " + err.Error())
		}
		position := 0
		for _, p := range parts {
			start := max(position, headerLen)
			end := max(position+p.size, headerLen)
			spans = append(spans, Span{Packet: p.index, PES: number, Offset: start - headerLen, Len: end - start, Header: position < headerLen})
			position += p.size
		}
		parts, buf = nil, nil
	}
	for i, p := range Split(data) {
		header := ts.ParsePacket(p)
		if header.PID != pid || !header.HasPayload {
			continue
		}
		if header.PUSI {
			flush()
			number++
		}
		if number < 0 {
			continue
		}
		parts = append(parts, part{index: i, size: ts.PacketSize - header.PayloadOffset})
		buf = append(buf, p[header.PayloadOffset:]...)
	}
	flush()
	return
}

// PacketAt returns the index of the packet that carries the byte at offset of
// the payload of PES packet number pes on pid.
func PacketAt(data []byte, pid uint16, pes int, offset int) (index int) {
	for _, span := range Spans(data, pid) {
		if span.PES == pes && offset >= span.Offset && offset < span.Offset+span.Len {
			index = span.Packet
			return
		}
	}
	panic("tstest: no packet carries that byte")
}

// ContinuityErrors returns the losses a strict continuity check finds in
// data: every continuity_counter jump and every packet with
// transport_error_indicator. InputOffset is the byte offset of the packet.
func ContinuityErrors(data []byte) (losses []ts.Loss) {
	type state struct {
		last      uint8
		previous  []byte
		duplicate bool
	}
	states := map[uint16]*state{}
	for i, p := range Split(data) {
		header := ts.ParsePacket(p)
		offset := int64(i) * ts.PacketSize
		if header.TEI || !header.Valid {
			losses = append(losses, ts.Loss{PID: header.PID, InputOffset: offset, Packets: 1, Cause: ts.CauseTransportError})
			continue
		}
		if header.PID == ts.PIDNull {
			continue
		}
		s := states[header.PID]
		switch {
		case s == nil:
			s = &state{last: header.CC}
			states[header.PID] = s
		case header.HasPayload && header.CC == s.last && !s.duplicate && sameButPCR(s.previous, p):
			// Checked before discontinuity_indicator: a duplicate repeats it too.
			s.duplicate = true
			continue
		case header.Discontinuity:
			s.last, s.duplicate = header.CC, false
		case !header.HasPayload:
			if header.CC != s.last {
				losses = append(losses, ts.Loss{PID: header.PID, InputOffset: offset, Packets: int((header.CC - s.last) & 0x0F), Cause: ts.CauseContinuity})
				s.last = header.CC
			}
			continue
		case header.CC == (s.last+1)&0x0F:
			s.last, s.duplicate = header.CC, false
		default:
			losses = append(losses, ts.Loss{PID: header.PID, InputOffset: offset, Packets: int((header.CC - s.last - 1) & 0x0F), Cause: ts.CauseContinuity})
			s.last, s.duplicate = header.CC, false
		}
		if header.HasPayload {
			s.previous = p
		}
	}
	return
}

// sameButPCR reports whether b repeats a: every byte is equal, except that
// the adaptation field (which may carry a different PCR) is only compared by
// its length.
func sameButPCR(a []byte, b []byte) (ok bool) {
	if len(a) != len(b) || !bytes.Equal(a[:4], b[:4]) {
		return
	}
	offset := 4
	if a[3]&0x20 != 0 {
		if a[4] != b[4] {
			return
		}
		offset = min(5+int(a[4]), len(a))
	}
	ok = bytes.Equal(a[offset:], b[offset:])
	return
}

// repeater is the io.Reader returned by Reader.
type repeater struct {
	data    []byte
	advance map[uint16]uint8
	shift   map[uint16]uint8
	n       int
	pos     int
}

// Reader returns an io.Reader that generates n repetitions of data without
// holding them in memory. Continuity counters are restamped so that every
// PID stays continuous across repetitions; time stamps simply repeat.
func Reader(data []byte, n int) (r io.Reader) {
	rep := &repeater{data: data, n: n, advance: map[uint16]uint8{}, shift: map[uint16]uint8{}}
	for _, p := range Split(data) {
		if header := ts.ParsePacket(p); header.HasPayload && header.PID != ts.PIDNull {
			rep.advance[header.PID]++
		}
	}
	r = rep
	return
}

// Read implements io.Reader.
func (r *repeater) Read(p []byte) (n int, err error) {
	for n < len(p) {
		if r.n == 0 {
			err = io.EOF
			return
		}
		index := r.pos / ts.PacketSize * ts.PacketSize
		packet := [ts.PacketSize]byte(r.data[index : index+ts.PacketSize])
		if pid := uint16(packet[1]&0x1F)<<8 | uint16(packet[2]); pid != ts.PIDNull {
			packet[3] = packet[3]&0xF0 | (packet[3]+r.shift[pid])&0x0F
		}
		k := copy(p[n:], packet[r.pos-index:])
		n += k
		r.pos += k
		if r.pos == len(r.data) {
			r.pos = 0
			r.n--
			for pid, advance := range r.advance {
				r.shift[pid] = (r.shift[pid] + advance) & 0x0F
			}
		}
	}
	return
}
