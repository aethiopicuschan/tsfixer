package tstest_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

const (
	pmtPID   uint16 = 0x1F0
	videoPID uint16 = 0x100
	audioPID uint16 = 0x110
)

// payload returns n bytes that depend on seed.
func payload(seed int, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(seed*31 + i*7 + i/251)
	}
	return out
}

// pes returns the i-th PES packet of the fixture.
func pes(i int, size int) ts.PES {
	return ts.PES{
		Header:  ts.PESHeader{StreamID: 0xE0, PTS: ts.Timestamp(3003 * (i + 1)), DTS: ts.Timestamp(3003 * i), Unbounded: true},
		Payload: payload(i, size),
	}
}

// fixture builds a small stream: PSI, then four video and audio PES packets.
func fixture() []byte {
	b := tstest.NewBuilder().AddProgram(ts.Program{
		Number: 1,
		PMTPID: pmtPID,
		PCRPID: videoPID,
		Streams: []ts.Stream{
			{PID: videoPID, Type: ts.StreamTypeMPEG2Video},
			{PID: audioPID, Type: ts.StreamTypeAACADTS},
		},
	})
	b.PSI()
	for i := range 4 {
		b.PESWithPCR(videoPID, pes(i, 1000), map[int]ts.PCR{0: ts.PCR(27000000 + 900900*i), 2: ts.PCR(27000300 + 900900*i)})
		b.PES(audioPID, ts.PES{Header: ts.PESHeader{StreamID: 0xC0, PTS: ts.Timestamp(1920 * i), DTS: ts.NoTimestamp}, Payload: payload(100+i, 300)})
		b.PCR(0x1FF, ts.PCR(27000000+900900*i))
		b.Null(1)
	}
	return b.Bytes()
}

func TestBuilder(t *testing.T) {
	t.Parallel()

	data := fixture()
	assert.Zero(t, len(data)%ts.PacketSize)
	assert.Empty(t, tstest.ContinuityErrors(data))
	for _, packet := range tstest.Split(data) {
		assert.True(t, ts.ParsePacket(packet).Valid)
	}

	units, err := tstest.Demux(data, ts.StreamTypeMPEG2Video)
	assert.NoError(t, err)
	if assert.Len(t, units[videoPID], 4) {
		for i, u := range units[videoPID] {
			assert.Equal(t, pes(i, 1000).Header, u.Header)
			assert.Equal(t, pes(i, 1000).Payload, u.Payload)
			assert.Equal(t, ts.PCR(27000000+900900*i), u.PCR)
			assert.False(t, u.Damaged())
		}
	}
	es, err := tstest.ES(data, audioPID)
	assert.NoError(t, err)
	assert.Equal(t, bytes.Join([][]byte{payload(100, 300), payload(101, 300), payload(102, 300), payload(103, 300)}, nil), es)

	list, err := tstest.PESOf(data, audioPID)
	assert.NoError(t, err)
	if assert.Len(t, list, 4) {
		assert.Equal(t, ts.Timestamp(1920*3), list[3].Header.PTS)
		assert.Len(t, list[3].RawHeader, 14)
	}
}

func TestBuilder_Programs(t *testing.T) {
	t.Parallel()

	b := tstest.NewBuilder()
	b.AddProgram(ts.Program{Number: 1, PMTPID: pmtPID, PCRPID: ts.PIDNull, Streams: []ts.Stream{{PID: videoPID, Type: ts.StreamTypeMPEG2Video}}})
	b.AddProgram(ts.Program{Number: 2, PMTPID: pmtPID + 1, PCRPID: ts.PIDNull, Streams: []ts.Stream{{PID: audioPID, Type: ts.StreamTypeAACADTS}}})
	b.PSI()
	b.RemoveProgram(1).RemoveProgram(9)
	b.AddProgram(ts.Program{Number: 2, PMTPID: pmtPID + 1, PCRPID: ts.PIDNull, Version: 1, Streams: []ts.Stream{{PID: audioPID + 1, Type: ts.StreamTypeAACADTS}}})
	b.PSI()
	assert.Equal(t, 5, b.Len())

	var got [][3]uint16
	_, err := io.Copy(io.Discard, ts.NewTransformer(bytes.NewReader(b.Bytes()), ts.Config{
		Select: func(program ts.Program, stream ts.Stream) ts.Handler {
			got = append(got, [3]uint16{program.Number, uint16(program.Version), stream.PID})
			return nil
		},
	}))
	assert.NoError(t, err)
	assert.Equal(t, [][3]uint16{{1, 0, videoPID}, {1, 0, videoPID}, {2, 0, audioPID}, {2, 0, audioPID}, {2, 1, audioPID + 1}}, got)
}

func TestBuilder_Misuse(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name string
		call func()
	}{
		{name: "program without PMT PID", call: func() { tstest.NewBuilder().AddProgram(ts.Program{Number: 1}) }},
		{name: "raw packet of the wrong size", call: func() { tstest.NewBuilder().Raw([]byte{0x47}) }},
		{name: "section too large", call: func() { tstest.NewBuilder().Section(0x20, make([]byte, 200)) }},
		{name: "PES packet too large", call: func() {
			tstest.NewBuilder().PES(audioPID, ts.PES{Header: ts.PESHeader{StreamID: 0xC0}, Payload: make([]byte, 70000)})
		}},
		{name: "PES packet too large with PCR", call: func() {
			tstest.NewBuilder().PESWithPCR(audioPID, ts.PES{Header: ts.PESHeader{StreamID: 0xC0}, Payload: make([]byte, 70000)}, map[int]ts.PCR{0: 1})
		}},
		{name: "split of unaligned data", call: func() { tstest.Split(make([]byte, 100)) }},
		{name: "drop out of range", call: func() { tstest.Drop(fixture(), 100000) }},
		{name: "drop range out of range", call: func() { tstest.DropRange(fixture(), 3, 2) }},
		{name: "drop of PID out of range", call: func() { tstest.DropOf(fixture(), videoPID, 0, 1000) }},
		{name: "corrupt out of range", call: func() { tstest.Corrupt(fixture(), 0, 180, 20) }},
		{name: "cut out of range", call: func() { tstest.CutBytes(fixture(), -1, 2) }},
		{name: "no packet at offset", call: func() { tstest.PacketAt(fixture(), videoPID, 0, 5000) }},
		{name: "spans of a damaged stream", call: func() {
			tstest.Spans(tstest.Corrupt(fixture(), tstest.PacketsOf(fixture(), videoPID)[0], 14, 3), videoPID)
		}},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Panics(t, tc.call)
		})
	}
}

func TestPacketize(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name string
		pes  ts.PES
		pcrs map[int]ts.PCR
		want int
	}{
		{name: "one packet", pes: pes(0, 100), want: 1},
		{name: "exactly one packet", pes: pes(0, 184-19), want: 1},
		{name: "one byte more", pes: pes(0, 184-19+1), want: 2},
		{name: "one byte less needs a one byte adaptation field", pes: pes(0, 184-19-1), want: 1},
		{name: "random access", pes: ts.PES{Header: pes(0, 0).Header, Payload: payload(1, 184-19), RandomAccess: true}, want: 2},
		{name: "raw header", pes: ts.PES{RawHeader: []byte{0, 0, 1, 0xBF, 0, 0}, Payload: payload(2, 400)}, want: 3},
		{name: "PCR in the first packet", pes: pes(0, 184-19), pcrs: map[int]ts.PCR{0: 12345678}, want: 2},
		{name: "PCR and random access", pes: ts.PES{Header: pes(0, 0).Header, Payload: payload(1, 500), RandomAccess: true}, pcrs: map[int]ts.PCR{0: 1, 1: 2}, want: 3},
		{name: "raw header with PCR", pes: ts.PES{RawHeader: []byte{0, 0, 1, 0xBF, 0, 0}, Payload: payload(2, 400)}, pcrs: map[int]ts.PCR{2: 99}, want: 3},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cc := uint8(14)
			packets := tstest.Packetize(videoPID, tc.pes, &cc, tc.pcrs)
			assert.Len(t, packets, tc.want)
			assert.Equal(t, uint8(14+tc.want)&0x0F, cc)
			if len(tc.pcrs) == 0 {
				assert.Equal(t, tc.want, ts.PacketCount(tc.pes))
			}

			var data []byte
			for i, packet := range packets {
				header := ts.ParsePacket(packet)
				assert.True(t, header.Valid)
				assert.Equal(t, videoPID, header.PID)
				assert.Equal(t, i == 0, header.PUSI)
				assert.Equal(t, uint8(14+i)&0x0F, header.CC)
				assert.Equal(t, i == 0 && tc.pes.RandomAccess, header.RandomAccess)
				pcr, ok := tc.pcrs[i]
				assert.Equal(t, ok, header.HasPCR)
				if ok {
					assert.Equal(t, pcr, header.PCR)
				}
				data = append(data, packet[header.PayloadOffset:]...)
			}
			_, headerLen, _, err := ts.ParsePESHeader(data)
			assert.NoError(t, err)
			assert.Equal(t, tc.pes.Payload, data[headerLen:])
		})
	}
}

func TestInterleave(t *testing.T) {
	t.Parallel()

	sequence := func(id byte, n int) [][]byte {
		var out [][]byte
		for i := range n {
			out = append(out, []byte{id, byte(i)})
		}
		return out
	}

	testcases := []struct {
		name      string
		sequences [][][]byte
		want      []byte
	}{
		{name: "nothing", want: nil},
		{name: "one sequence", sequences: [][][]byte{sequence('a', 2)}, want: []byte{'a', 0, 'a', 1}},
		{name: "even", sequences: [][][]byte{sequence('a', 2), sequence('b', 2)}, want: []byte{'a', 0, 'b', 0, 'a', 1, 'b', 1}},
		{
			name:      "uneven",
			sequences: [][][]byte{sequence('a', 4), sequence('b', 1), nil},
			want:      []byte{'a', 0, 'a', 1, 'b', 0, 'a', 2, 'a', 3},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tstest.Interleave(tc.sequences...))
		})
	}
}

func TestDamage(t *testing.T) {
	t.Parallel()

	data := fixture()
	video := tstest.PacketsOf(data, videoPID)
	count := len(data) / ts.PacketSize

	testcases := []struct {
		name string
		// damage returns the damaged stream.
		damage func() []byte
		// wantPackets is the expected number of whole packets.
		wantPackets int
		// wantLosses is the expected result of ContinuityErrors.
		wantLosses []ts.Loss
	}{
		{
			name:        "Drop",
			damage:      func() []byte { return tstest.Drop(data, video[1], video[2]) },
			wantPackets: count - 2,
			wantLosses:  []ts.Loss{{PID: videoPID, InputOffset: int64(video[3]-2) * ts.PacketSize, Packets: 2, Cause: ts.CauseContinuity}},
		},
		{
			name:        "Drop nothing",
			damage:      func() []byte { return tstest.Drop(data) },
			wantPackets: count,
		},
		{
			name:        "DropRange",
			damage:      func() []byte { return tstest.DropRange(data, video[1], video[1]+3) },
			wantPackets: count - 3,
			wantLosses:  []ts.Loss{{PID: videoPID, InputOffset: int64(video[1]) * ts.PacketSize, Packets: 3, Cause: ts.CauseContinuity}},
		},
		{
			name:        "DropOf",
			damage:      func() []byte { return tstest.DropOf(data, videoPID, 7, 9) },
			wantPackets: count - 2,
			wantLosses:  []ts.Loss{{PID: videoPID, InputOffset: int64(video[9]-2) * ts.PacketSize, Packets: 2, Cause: ts.CauseContinuity}},
		},
		{
			name:        "SetTEI",
			damage:      func() []byte { return tstest.SetTEI(data, video[1]) },
			wantPackets: count,
			wantLosses: []ts.Loss{
				{PID: videoPID, InputOffset: int64(video[1]) * ts.PacketSize, Packets: 1, Cause: ts.CauseTransportError},
				{PID: videoPID, InputOffset: int64(video[2]) * ts.PacketSize, Packets: 1, Cause: ts.CauseContinuity},
			},
		},
		{
			name:        "Corrupt payload",
			damage:      func() []byte { return tstest.Corrupt(data, video[1], 100, 10) },
			wantPackets: count,
		},
		{
			name:        "Scramble",
			damage:      func() []byte { return tstest.Scramble(data, video[1]) },
			wantPackets: count,
		},
		{
			name:        "Duplicate",
			damage:      func() []byte { return tstest.Duplicate(data, video[1]) },
			wantPackets: count + 1,
		},
		{
			name:        "Duplicate twice",
			damage:      func() []byte { return tstest.Duplicate(tstest.Duplicate(data, video[1]), video[1]) },
			wantPackets: count + 2,
			wantLosses:  []ts.Loss{{PID: videoPID, InputOffset: int64(video[1]+2) * ts.PacketSize, Packets: 15, Cause: ts.CauseContinuity}},
		},
		{
			name:        "CutBytes",
			damage:      func() []byte { return tstest.CutBytes(data, 10, ts.PacketSize) },
			wantPackets: count - 1,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			original := append([]byte{}, data...)
			out := tc.damage()
			assert.Equal(t, original, data, "input was modified")
			assert.Equal(t, tc.wantPackets*ts.PacketSize, len(out))
			if tc.name != "CutBytes" {
				assert.Equal(t, tc.wantLosses, tstest.ContinuityErrors(out))
			}
		})
	}
}

func TestScramble(t *testing.T) {
	t.Parallel()

	data := fixture()
	index := tstest.PacketsOf(data, videoPID)[1]
	out := tstest.Scramble(data, index)
	before := ts.ParsePacket(tstest.Split(data)[index])
	after := ts.ParsePacket(tstest.Split(out)[index])
	assert.Zero(t, before.Scrambling)
	assert.NotZero(t, after.Scrambling)
	assert.Equal(t, before.CC, after.CC)
	assert.NotEqual(t, tstest.Split(data)[index][before.PayloadOffset:], tstest.Split(out)[index][before.PayloadOffset:])
}

func TestInspect(t *testing.T) {
	t.Parallel()

	data := fixture()

	// WithoutPID removes the PIDs and the null packets and nothing else.
	rest := tstest.WithoutPID(data, videoPID)
	assert.Empty(t, tstest.PacketsOf(rest, videoPID))
	assert.Empty(t, tstest.PacketsOf(rest, ts.PIDNull))
	assert.Len(t, tstest.PacketsOf(rest, audioPID), len(tstest.PacketsOf(data, audioPID)))
	assert.Len(t, tstest.PacketsOf(rest, ts.PIDPAT), 1)

	// Spans cover every payload byte exactly once.
	spans := tstest.Spans(data, videoPID)
	assert.Len(t, spans, len(tstest.PacketsOf(data, videoPID)))
	covered := map[int]int{}
	for _, s := range spans {
		assert.Equal(t, covered[s.PES], s.Offset)
		assert.Equal(t, s.Offset == 0 && s.Len < 184, s.Header)
		covered[s.PES] += s.Len
		if s.Len > 0 {
			assert.Equal(t, s.Packet, tstest.PacketAt(data, videoPID, s.PES, s.Offset))
			assert.Equal(t, s.Packet, tstest.PacketAt(data, videoPID, s.PES, s.Offset+s.Len-1))
			packet := tstest.Split(data)[s.Packet]
			assert.Equal(t, pes(s.PES, 1000).Payload[s.Offset:s.Offset+s.Len], packet[ts.PacketSize-s.Len:])
		}
	}
	assert.Equal(t, map[int]int{0: 1000, 1: 1000, 2: 1000, 3: 1000}, covered)

	// Packets before the first PES start are not listed.
	first := tstest.PacketsOf(data, videoPID)[0]
	assert.Len(t, tstest.Spans(tstest.Drop(data, first), videoPID), len(spans)-len(spans)/4)

	// UnitsOf on a PID that no PMT lists finds nothing.
	units, err := tstest.UnitsOf(data, 0x1234)
	assert.NoError(t, err)
	assert.Empty(t, units)

	// A stream that is not a transport stream reports the error.
	_, err = tstest.Demux([]byte("tsfixer"), ts.StreamTypeMPEG2Video)
	assert.Error(t, err)
}

func TestContinuityErrors(t *testing.T) {
	t.Parallel()

	packet := func(head ...byte) []byte {
		p := make([]byte, ts.PacketSize)
		copy(p, head)
		return p
	}
	join := func(packets ...[]byte) []byte { return bytes.Join(packets, nil) }

	testcases := []struct {
		name string
		data []byte
		want []ts.Loss
	}{
		{name: "empty"},
		{
			name: "adaptation only packets do not count",
			data: join(packet(0x47, 0x01, 0x00, 0x15), packet(0x47, 0x01, 0x00, 0x25, 183), packet(0x47, 0x01, 0x00, 0x16)),
		},
		{
			name: "adaptation only packet with a wrong counter",
			data: join(packet(0x47, 0x01, 0x00, 0x15), packet(0x47, 0x01, 0x00, 0x27, 183)),
			want: []ts.Loss{{PID: 0x100, InputOffset: 188, Packets: 2, Cause: ts.CauseContinuity}},
		},
		{
			name: "discontinuity_indicator",
			data: join(packet(0x47, 0x01, 0x00, 0x15), packet(0x47, 0x01, 0x00, 0x3A, 1, 0x80), packet(0x47, 0x01, 0x00, 0x1B)),
		},
		{
			name: "null packets are ignored",
			data: join(packet(0x47, 0x1F, 0xFF, 0x15), packet(0x47, 0x1F, 0xFF, 0x19)),
		},
		{
			name: "invalid header",
			data: join(packet(0x47, 0x01, 0x00, 0x05)),
			want: []ts.Loss{{PID: 0x100, InputOffset: 0, Packets: 1, Cause: ts.CauseTransportError}},
		},
		{
			name: "same counter with different content",
			data: join(packet(0x47, 0x01, 0x00, 0x15, 1), packet(0x47, 0x01, 0x00, 0x15, 2)),
			want: []ts.Loss{{PID: 0x100, InputOffset: 188, Packets: 15, Cause: ts.CauseContinuity}},
		},
		{
			name: "PIDs are independent",
			data: join(packet(0x47, 0x01, 0x00, 0x15), packet(0x47, 0x01, 0x01, 0x19), packet(0x47, 0x01, 0x00, 0x16), packet(0x47, 0x01, 0x01, 0x1A)),
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tstest.ContinuityErrors(tc.data))
		})
	}
}

func TestReader(t *testing.T) {
	t.Parallel()

	data := fixture()

	testcases := []struct {
		name   string
		repeat int
		size   int
	}{
		{name: "none", repeat: 0, size: 100},
		{name: "once", repeat: 1, size: 100},
		{name: "many with a small buffer", repeat: 20, size: 7},
		{name: "many with a large buffer", repeat: 20, size: 1 << 16},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			original := append([]byte{}, data...)
			var out []byte
			reader := tstest.Reader(data, tc.repeat)
			buffer := make([]byte, tc.size)
			for {
				n, err := reader.Read(buffer)
				out = append(out, buffer[:n]...)
				if err != nil {
					assert.Equal(t, io.EOF, err)
					break
				}
			}
			assert.Equal(t, original, data, "input was modified")
			assert.Len(t, out, tc.repeat*len(data))
			assert.Empty(t, tstest.ContinuityErrors(out))
			if tc.repeat > 0 {
				assert.Equal(t, data, out[:len(data)])
				units, err := tstest.UnitsOf(out, videoPID)
				assert.NoError(t, err)
				assert.Len(t, units, 4*tc.repeat)
				for _, u := range units {
					assert.False(t, u.Damaged())
				}
			}
		})
	}
}
