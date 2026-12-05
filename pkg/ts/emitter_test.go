package ts_test

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

// videoPacket builds a packet on the video PID from an adaptation field
// (flags and optional fields; nil for none) and a payload. A payload shorter
// than the room left is preceded by stuffing; a nil payload gives a packet
// without payload.
func videoPacket(cc uint8, pusi bool, priority bool, field []byte, payload []byte) []byte {
	packet := make([]byte, ts.PacketSize)
	packet[0] = ts.SyncByte
	packet[1] = byte(videoPID >> 8)
	if pusi {
		packet[1] |= 0x40
	}
	if priority {
		packet[1] |= 0x20
	}
	packet[2] = byte(videoPID & 0xFF)
	packet[3] = cc & 0x0F
	offset := ts.PacketSize - len(payload)
	if payload != nil {
		packet[3] |= 0x10
	}
	if offset > 4 {
		packet[3] |= 0x20
		packet[4] = byte(offset - 5)
		for i := 5; i < offset; i++ {
			packet[i] = 0xFF
		}
		if offset > 5 {
			packet[5] = 0
		}
		copy(packet[5:], field)
	}
	copy(packet[offset:], payload)
	return packet
}

// adaptationContent returns the adaptation field of packet without stuffing
// and with random_access_indicator and ES priority cleared.
func adaptationContent(packet []byte) []byte {
	if packet[3]&0x20 == 0 || packet[4] == 0 {
		return nil
	}
	field := append([]byte{}, packet[5:5+int(packet[4])]...)
	field[0] &^= 0x60
	if field = bytes.TrimRight(field, "\xFF"); len(field) == 1 && field[0] == 0 {
		return nil
	}
	return field
}

func TestTransformer_ReplaceKeepsAdaptationFields(t *testing.T) {
	t.Parallel()

	pcrAndPrivate := []byte{0x12, 0x00, 0x00, 0x00, 0x80, 0x7E, 0x11, 3, 0xA1, 0xA2, 0xA3}
	opcrSpliceExtension := []byte{0x0D, 0x00, 0x00, 0x01, 0x00, 0x7E, 0x22, 0x05, 2, 0x1F, 0x7F}
	hugePrivate := append([]byte{0x02, 170}, bytes.Repeat([]byte{0xB0}, 170)...)
	pcrOnly := []byte{0x10, 0x00, 0x00, 0x02, 0x00, 0x7E, 0x33}
	randomAccess := []byte{0x40}
	header, err := ts.AppendPESHeader(nil, videoPES(0, 0).Header, 0)
	assert.NoError(t, err)
	body := pattern(1, 172-len(header)+172+11+184)

	b := tstest.NewBuilder().AddProgram(ts.Program{Number: 1, PMTPID: pmtPID, PCRPID: videoPID, Streams: []ts.Stream{{PID: videoPID, Type: ts.StreamTypeMPEG2Video}}})
	b.PSI()
	first := b.Len()
	b.Raw(videoPacket(0, true, true, pcrAndPrivate, append(append([]byte{}, header...), body[:172-len(header)]...)))
	b.Raw(videoPacket(1, false, false, opcrSpliceExtension, body[172-len(header):][:172]))
	b.Raw(videoPacket(2, false, false, hugePrivate, body[172-len(header)+172:][:11]))
	b.Raw(videoPacket(2, false, false, pcrOnly, nil))
	b.Raw(videoPacket(3, false, false, nil, body[172-len(header)+172+11:]))
	b.SetCC(videoPID, 4)
	b.PES(videoPID, ts.PES{Header: videoPES(1, 0).Header, Payload: pattern(2, 400), RandomAccess: true})
	b.Raw(videoPacket(6, false, false, randomAccess[:0], nil))
	b.SetCC(videoPID, 7)
	b.PES(videoPID, videoPES(2, 300))
	input := b.Bytes()

	units, err := tstest.UnitsOf(input, videoPID)
	assert.NoError(t, err)
	if assert.Len(t, units, 3) {
		assert.Equal(t, body, units[0].Payload)
		assert.False(t, units[0].Damaged())
		assert.Equal(t, 5, units[0].Packets())
	}

	testcases := []struct {
		name string
		// sizes lists the payload sizes of the PES packets that replace the first unit.
		sizes []int
		// wantKinds describes the five slots of the unit afterwards:
		// 'P' payload, 'A' adaptation only, 'N' null.
		wantKinds string
		wantExtra int
	}{
		{name: "removed", sizes: nil, wantKinds: "AAAAN"},
		{name: "one small PES packet", sizes: []int{20}, wantKinds: "PAAAN"},
		{name: "PES packets never start in a tiny slot", sizes: []int{20, 20, 20}, wantKinds: "PPAPN"},
		{name: "data may continue in a tiny slot", sizes: []int{20, 172 - 19 + 11 + 176 + 100}, wantKinds: "PPPPP"},
		{name: "same size", sizes: []int{len(body)}, wantKinds: "PPPPP"},
		// The slot that had no payload now carries some, so there is more room than before.
		{name: "all slots full", sizes: []int{172 - 19 + 172 + 11 + 176 + 184}, wantKinds: "PPPPP"},
		{name: "larger", sizes: []int{172 - 19 + 172 + 11 + 176 + 184 + 1}, wantKinds: "PPPPP", wantExtra: 1},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var pes []ts.PES
			for i, size := range tc.sizes {
				pes = append(pes, ts.PES{Header: videoPES(10+i, 0).Header, Payload: pattern(50+i, size), RandomAccess: i == 0})
			}
			done := false
			output, err := transform(input, ts.Config{Select: selectPID(videoPID, ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error {
				if done {
					return e.Keep(u)
				}
				done = true
				return e.Replace(u, pes...)
			}))})
			if !assert.NoError(t, err) {
				return
			}
			assert.Len(t, output, len(input)+tc.wantExtra*ts.PacketSize)
			assert.Empty(t, tstest.ContinuityErrors(output))

			before := tstest.Split(input)[first : first+5]
			after := tstest.Split(output)[first : first+5]
			kinds := ""
			for i, packet := range after {
				parsed := ts.ParsePacket(packet)
				assert.True(t, parsed.Valid, "slot %d", i)
				switch {
				case parsed.PID == ts.PIDNull:
					kinds += "N"
					continue
				case parsed.HasPayload:
					kinds += "P"
				default:
					kinds += "A"
				}
				// The adaptation field data is still in its packet.
				assert.Equal(t, adaptationContent(before[i]), adaptationContent(packet), "slot %d", i)
				assert.Equal(t, i == 0, parsed.Priority, "slot %d", i)
				assert.Equal(t, i == 0 && len(pes) > 0, parsed.RandomAccess, "slot %d", i)
			}
			assert.Equal(t, tc.wantKinds, kinds)
			assert.Equal(t, pcrValues(input, videoPID), pcrValues(output, videoPID))

			got, err := tstest.PESOf(output, videoPID)
			assert.NoError(t, err)
			if assert.Len(t, got, len(pes)+2) {
				for i := range pes {
					assert.Equal(t, pes[i].Header, got[i].Header)
					assert.True(t, bytes.Equal(pes[i].Payload, got[i].Payload), "PES %d", i)
				}
				assert.True(t, bytes.Equal(pattern(2, 400), got[len(pes)].Payload))
				assert.True(t, got[len(pes)].RandomAccess)
			}
		})
	}
}

func TestTransformer_KeepAfterRewrite(t *testing.T) {
	t.Parallel()

	// The video PID carries adaptation-only PCR packets between its PES packets.
	b := tstest.NewBuilder().AddProgram(ts.Program{Number: 1, PMTPID: pmtPID, PCRPID: videoPID, Streams: []ts.Stream{{PID: videoPID, Type: ts.StreamTypeMPEG2Video}}})
	b.PSI()
	for i := range 8 {
		b.PES(videoPID, videoPES(i, 700))
		b.PCR(videoPID, ts.PCR(27000000+900900*i))
	}
	input := b.Bytes()

	testcases := []struct {
		name string
		// handler rewrites something on the first unit.
		first func(u *ts.Unit, e *ts.Emitter) error
		// wantUnits is the expected number of PES packets afterwards.
		wantUnits  int
		wantLosses int
	}{
		{
			name: "replace by a larger PES packet shifts every later counter",
			first: func(u *ts.Unit, e *ts.Emitter) error {
				return e.Replace(u, ts.PES{Header: u.Header, Payload: pattern(9, 1500)})
			},
			wantUnits: 8,
		},
		{
			name: "replace by nothing",
			first: func(u *ts.Unit, e *ts.Emitter) error {
				return e.Replace(u)
			},
			wantUnits: 7,
		},
		{
			name: "insert in front",
			first: func(u *ts.Unit, e *ts.Emitter) error {
				if err := e.InsertBefore(u, ts.PES{Header: u.Header, Payload: pattern(9, 500)}); err != nil {
					return err
				}
				return e.Keep(u)
			},
			wantUnits: 9,
		},
		{
			name: "append before keeping",
			first: func(u *ts.Unit, e *ts.Emitter) error {
				if err := e.Append(ts.PES{Header: u.Header, Payload: pattern(9, 500)}); err != nil {
					return err
				}
				return e.Keep(u)
			},
			wantUnits: 9,
		},
		{
			name: "MarkLoss on a kept unit",
			first: func(u *ts.Unit, e *ts.Emitter) error {
				e.MarkLoss()
				return e.Keep(u)
			},
			wantUnits:  8,
			wantLosses: 1,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			seen := 0
			output, err := transform(input, ts.Config{Select: selectPID(videoPID, ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error {
				seen++
				if seen == 3 {
					return tc.first(u, e)
				}
				return e.Keep(u)
			}))})
			if !assert.NoError(t, err) {
				return
			}
			assert.Len(t, tstest.ContinuityErrors(output), tc.wantLosses)
			assert.Equal(t, pcrValues(input, videoPID), pcrValues(output, videoPID))
			units, err := tstest.UnitsOf(output, videoPID)
			assert.NoError(t, err)
			assert.Len(t, units, tc.wantUnits)
			if tc.name == "append before keeping" && assert.Len(t, units, 9) {
				assert.True(t, bytes.Equal(pattern(9, 500), units[2].Payload))
				assert.True(t, bytes.Equal(videoPES(2, 700).Payload, units[3].Payload))
			}
		})
	}
}

func TestTransformer_DuplicateAfterRewrite(t *testing.T) {
	t.Parallel()

	input := buildStream(streamOptions{frames: 4})
	spans := tstest.Spans(input, audioPID)
	// The second packet of an audio PES packet is repeated, and the unit is
	// split right after its first copy.
	damaged := tstest.Duplicate(input, spans[5].Packet)

	output, err := transform(damaged, ts.Config{
		MaxUnitBytes: 300,
		Select: selectPID(audioPID, ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error {
			if u.Closed != ts.CloseSplit || u.Continuation {
				return e.Keep(u)
			}
			return e.Replace(u, ts.PES{Header: u.Header, Payload: u.Payload})
		})),
	})
	assert.NoError(t, err)
	assert.Empty(t, tstest.ContinuityErrors(output))
	assert.Len(t, output, len(damaged))
	// The repetition lost its original and became a null packet.
	assert.Len(t, tstest.PacketsOf(output, ts.PIDNull), len(tstest.PacketsOf(damaged, ts.PIDNull))+1)
	want, err := tstest.ES(input, audioPID)
	assert.NoError(t, err)
	got, err := tstest.ES(output, audioPID)
	assert.NoError(t, err)
	assert.True(t, bytes.Equal(want, got))
}

func TestTransformer_RawHeader(t *testing.T) {
	t.Parallel()

	// A PES header with stuffing bytes, as some multiplexers write it.
	stuffed := []byte{0x00, 0x00, 0x01, 0xC0, 0x00, 0x0B, 0x84, 0x80, 0x08, 0x21, 0x00, 0x01, 0x00, 0x01, 0xFF, 0xFF, 0xFF}
	unboundedVideo := []byte{0x00, 0x00, 0x01, 0xE0, 0x00, 0x00, 0x80, 0x00, 0x02, 0xFF, 0xFF}
	boundedVideo := []byte{0x00, 0x00, 0x01, 0xE1, 0x00, 0x07, 0x80, 0x00, 0x00}

	testcases := []struct {
		name string
		raw  []byte
		// size is the payload size of the replacement.
		size         int
		wantErr      error
		wantDeclared int
	}{
		{name: "stuffing is kept and the length patched", raw: stuffed, size: 500, wantDeclared: 500},
		{name: "unbounded stays unbounded", raw: unboundedVideo, size: 500, wantDeclared: -1},
		{name: "bounded video grows", raw: boundedVideo, size: 60000, wantDeclared: 60000},
		{name: "bounded video too large becomes unbounded", raw: boundedVideo, size: 70000, wantDeclared: -1},
		{name: "bounded audio too large", raw: stuffed, size: 70000, wantErr: tsferrors.ErrPESTooLarge},
		{name: "raw header without start code", raw: []byte{1, 2, 3, 4, 5, 6, 7}, size: 10, wantErr: tsferrors.ErrInvalidPES},
		{name: "raw header too short", raw: []byte{0, 0, 1}, size: 10, wantErr: tsferrors.ErrInvalidPES},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			pes := ts.PES{RawHeader: tc.raw, Payload: pattern(3, tc.size)}
			original := append([]byte{}, tc.raw...)
			data, next, err := ts.AppendPackets(nil, audioPID, 9, pes)
			assert.Equal(t, original, tc.raw, "raw header was modified")
			if tc.wantErr != nil {
				assert.ErrorIs(t, err, tc.wantErr)
				assert.Empty(t, data)
				assert.Equal(t, uint8(9), next)
				assert.Zero(t, ts.PacketCount(pes))
				return
			}
			if !assert.NoError(t, err) {
				return
			}
			assert.Equal(t, len(data)/ts.PacketSize, ts.PacketCount(pes))
			assert.Equal(t, uint8(9+len(data)/ts.PacketSize)&0x0F, next)

			b := tstest.NewBuilder().AddProgram(ts.Program{Number: 1, PMTPID: pmtPID, PCRPID: ts.PIDNull, Streams: []ts.Stream{{PID: audioPID, Type: ts.StreamTypeAACADTS}}})
			b.PSI()
			for _, packet := range tstest.Split(data) {
				b.Raw(packet)
			}
			units, err := tstest.UnitsOf(b.Bytes(), audioPID)
			assert.NoError(t, err)
			if assert.Len(t, units, 1) {
				assert.Len(t, units[0].RawHeader, len(tc.raw))
				assert.Equal(t, tc.raw[6:], units[0].RawHeader[6:])
				assert.Equal(t, tc.wantDeclared, units[0].DeclaredLength)
				assert.True(t, bytes.Equal(pes.Payload, units[0].Payload))
			}
		})
	}
}

func TestPacketCount(t *testing.T) {
	t.Parallel()

	header := ts.PESHeader{StreamID: 0xC0, PTS: 0, DTS: ts.NoTimestamp}

	testcases := []struct {
		name string
		pes  []ts.PES
		want int
	}{
		{name: "nothing", want: 0},
		{name: "empty payload", pes: []ts.PES{{Header: header}}, want: 1},
		{name: "full packet", pes: []ts.PES{{Header: header, Payload: make([]byte, 170)}}, want: 1},
		{name: "one byte over", pes: []ts.PES{{Header: header, Payload: make([]byte, 171)}}, want: 2},
		{name: "random access costs two bytes", pes: []ts.PES{{Header: header, Payload: make([]byte, 169), RandomAccess: true}}, want: 2},
		{name: "every PES packet starts a packet", pes: []ts.PES{{Header: header, Payload: make([]byte, 10)}, {Header: header, Payload: make([]byte, 10)}}, want: 2},
		{name: "breaks start packets", pes: []ts.PES{{Header: header, Payload: make([]byte, 100), Breaks: []int{10, 20}}}, want: 3},
		{name: "too large", pes: []ts.PES{{Header: header, Payload: make([]byte, 70000)}}, want: 0},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, ts.PacketCount(tc.pes...))
			data, _, err := ts.AppendPackets(nil, audioPID, 0, tc.pes...)
			if err == nil {
				assert.Len(t, data, tc.want*ts.PacketSize)
			}
		})
	}
}

func TestAppendPackets_Breaks(t *testing.T) {
	t.Parallel()

	pes := ts.PES{Header: ts.PESHeader{StreamID: 0xE0, PTS: 1, DTS: ts.NoTimestamp, Unbounded: true}, Payload: pattern(4, 1000), Breaks: []int{300, 700}}
	prefix := []byte{1, 2, 3}
	data, next, err := ts.AppendPackets(prefix, videoPID, 15, pes)
	assert.NoError(t, err)
	assert.Equal(t, prefix, data[:3])
	data = data[3:]

	b := tstest.NewBuilder().AddProgram(ts.Program{Number: 1, PMTPID: pmtPID, PCRPID: ts.PIDNull, Streams: []ts.Stream{{PID: videoPID, Type: ts.StreamTypeMPEG2Video}}})
	b.PSI()
	for _, packet := range tstest.Split(data) {
		b.Raw(packet)
	}
	units, err := tstest.UnitsOf(b.Bytes(), videoPID)
	assert.NoError(t, err)
	if assert.Len(t, units, 1) {
		assert.True(t, bytes.Equal(pes.Payload, units[0].Payload))
		if assert.Len(t, units[0].Gaps, 2) {
			assert.Equal(t, 300, units[0].Gaps[0].Offset)
			assert.Equal(t, 700, units[0].Gaps[1].Offset)
			assert.Equal(t, 1, units[0].Gaps[0].Packets)
		}
	}
	// Seven packets and two skipped values after counter 15.
	assert.Len(t, data, 7*ts.PacketSize)
	assert.Equal(t, uint8(15+7+2)&0x0F, next)
}

// failingWriter fails after accepting limit bytes.
type failingWriter struct {
	limit int
	err   error
}

func (w *failingWriter) Write(p []byte) (int, error) {
	if len(p) > w.limit {
		n := w.limit
		w.limit = 0
		return n, w.err
	}
	w.limit -= len(p)
	return len(p), nil
}

func TestTransformer_WriteToError(t *testing.T) {
	t.Parallel()

	errSink := errors.New("sink failed")
	input := buildStream(streamOptions{frames: 200})

	testcases := []struct {
		name  string
		limit int
	}{
		{name: "at once", limit: 0},
		{name: "in the middle of a batch", limit: 1000},
		{name: "later", limit: 100000},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			transformer := ts.NewTransformer(bytes.NewReader(input), ts.Config{Select: selectMedia()})
			n, err := transformer.WriteTo(&failingWriter{limit: tc.limit, err: errSink})
			assert.Equal(t, int64(tc.limit), n)
			assert.ErrorIs(t, err, errSink)
			assert.ErrorIs(t, err, tsferrors.ErrFailedToWrite)

			// Nothing is lost: the rest can still be read.
			rest, err := io.ReadAll(transformer)
			assert.NoError(t, err)
			assert.True(t, bytes.Equal(input[tc.limit:], rest))
		})
	}
}

func TestTransformer_PATChange(t *testing.T) {
	t.Parallel()

	first := ts.Program{Number: 1, PMTPID: pmtPID, PCRPID: ts.PIDNull, Streams: []ts.Stream{{PID: videoPID, Type: ts.StreamTypeMPEG2Video}}}
	second := ts.Program{Number: 2, PMTPID: pmtPID + 1, PCRPID: ts.PIDNull, Streams: []ts.Stream{{PID: audioPID, Type: ts.StreamTypeAACADTS}}}
	b := tstest.NewBuilder().AddProgram(first).AddProgram(second)
	b.PSI()
	// Things on the PAT PID that must be ignored.
	b.Section(ts.PIDPAT, tstest.PMT(first))
	b.Raw(rawPacket(0x47, 0x40, 0x00, 0x12, 200))
	broken := tstest.PAT(1, 9)
	broken[len(broken)-1] ^= 0x01
	b.SetCC(ts.PIDPAT, 3).Section(ts.PIDPAT, broken)
	for i := range 3 {
		b.PES(videoPID, videoPES(i, 400))
		b.PES(audioPID, audioPES(i))
	}
	b.RemoveProgram(1).PSI()
	for i := 3; i < 6; i++ {
		b.PES(videoPID, videoPES(i, 400))
		b.PES(audioPID, audioPES(i))
	}
	// The PMT PID of the removed program is no longer interpreted.
	b.Section(pmtPID, tstest.PMT(first))
	b.PES(audioPID, audioPES(6))
	input := b.Bytes()

	handlers := map[uint16]*tstest.KeepAll{}
	calls := 0
	output, err := transform(input, ts.Config{Select: func(program ts.Program, stream ts.Stream) ts.Handler {
		calls++
		handlers[stream.PID] = &tstest.KeepAll{}
		return handlers[stream.PID]
	}})
	assert.NoError(t, err)
	assert.True(t, bytes.Equal(input, output))
	assert.Equal(t, 2, calls)
	if assert.Len(t, handlers, 2) {
		assert.Len(t, handlers[videoPID].Units, 3)
		assert.Equal(t, []ts.FlushReason{ts.FlushReselect}, handlers[videoPID].Flushes)
		assert.Equal(t, ts.CloseReselect, handlers[videoPID].Units[2].Closed)
		assert.Len(t, handlers[audioPID].Units, 7)
		assert.Equal(t, []ts.FlushReason{ts.FlushEndOfStream}, handlers[audioPID].Flushes)
	}
}
