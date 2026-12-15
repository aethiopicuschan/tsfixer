package ts_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

// exactVideoSize is the payload size of a video PES packet that fills exactly
// three transport packets (four with random_access_indicator).
const exactVideoSize = 3*184 - 19

// splitAtEnd is a unit size limit that cuts such a PES packet at its last packet.
const splitAtEnd = 3*184 - 1

// emptyContinuationStream builds a stream whose video PES packets fill three
// packets each, framed by two audio PES packets, and returns it with the
// packet indices of the video PES packet number 1.
func emptyContinuationStream() (data []byte, first int, last int) {
	b := tstest.NewBuilder().AddProgram(ts.Program{
		Number: 1,
		PMTPID: pmtPID,
		PCRPID: pcrPID,
		Streams: []ts.Stream{
			{PID: videoPID, Type: ts.StreamTypeMPEG2Video},
			{PID: audioPID, Type: ts.StreamTypeAACADTS},
		},
	})
	b.PSI()
	b.PES(audioPID, audioPES(0))
	for i := range 4 {
		b.PCR(pcrPID, ts.PCR(27000000+900900*i))
		from, to := b.PES(videoPID, videoPES(i, exactVideoSize))
		if i == 1 {
			first, last = from, to
		}
		b.Null(1)
	}
	b.PES(audioPID, audioPES(1))
	b.PES(audioPID, audioPES(2))
	b.Null(2)
	data = b.Bytes()
	return
}

func TestTransformer_EmptyContinuation(t *testing.T) {
	t.Parallel()

	clean, first, last := emptyContinuationStream()
	// Without the whole PES packet number 1 the continuation of number 0 is
	// delivered to report the loss, although it has no packet of its own.
	damaged := tstest.DropRange(clean, first, last+1)
	mark := ts.PES{Header: videoPES(9, 0).Header, Payload: []byte("MARK")}

	replace := func(u *ts.Unit, e *ts.Emitter) error {
		if u.Packets() > 0 {
			return e.Keep(u)
		}
		return e.Replace(u, mark)
	}
	insertBefore := func(u *ts.Unit, e *ts.Emitter) error {
		if u.Packets() == 0 {
			if err := e.InsertBefore(u, mark); err != nil {
				return err
			}
		}
		return e.Keep(u)
	}

	testcases := []struct {
		name string
		emit func(u *ts.Unit, e *ts.Emitter) error
		// lookahead emits nothing before Flush, so later units are retained.
		lookahead bool
	}{
		{name: "replace", emit: replace},
		{name: "insert before", emit: insertBefore},
		{name: "replace from flush", emit: replace, lookahead: true},
		{name: "insert before from flush", emit: insertBefore, lookahead: true},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var units, retained []*ts.Unit
			video := handler{
				unit: func(u *ts.Unit, e *ts.Emitter) error {
					units = append(units, u)
					if tc.lookahead {
						retained = append(retained, u)
						return nil
					}
					return tc.emit(u, e)
				},
				flush: func(e *ts.Emitter, reason ts.FlushReason) error {
					for _, u := range retained {
						if err := tc.emit(u, e); err != nil {
							return err
						}
					}
					retained = nil
					return nil
				},
			}
			output, err := transform(damaged, ts.Config{
				MaxUnitBytes: splitAtEnd,
				Select: func(program ts.Program, stream ts.Stream) ts.Handler {
					if stream.PID == videoPID {
						return video
					}
					// The audio handler emits nothing before the end, so
					// its first packet blocks the head of the output queue.
					return handler{}
				},
			})
			assert.NoError(t, err)

			if assert.Len(t, units, 4) {
				assert.Equal(t, ts.CloseSplit, units[0].Closed)
				assert.True(t, units[1].Continuation)
				assert.Equal(t, 0, units[1].Packets())
				assert.Empty(t, units[1].Payload)
				assert.Equal(t, []ts.Gap{{Offset: 0, Packets: 3, Cause: ts.CauseContinuity, InputOffset: int64(first+2) * ts.PacketSize}}, units[1].Gaps)
				assert.False(t, units[2].Continuation)
				assert.Equal(t, 3, units[2].LostBefore)
			}

			// The new PES packet sits where the lost one was and the PID is continuous.
			assert.Empty(t, tstest.ContinuityErrors(output))
			pes, err := tstest.PESOf(output, videoPID)
			assert.NoError(t, err)
			var payloads [][]byte
			for _, p := range pes {
				payloads = append(payloads, p.Payload)
			}
			assert.Equal(t, [][]byte{videoPES(0, exactVideoSize).Payload, mark.Payload, videoPES(2, exactVideoSize).Payload, videoPES(3, exactVideoSize).Payload}, payloads)
			assert.True(t, bytes.Equal(tstest.WithoutPID(damaged, videoPID), tstest.WithoutPID(output, videoPID)))
			assert.Len(t, tstest.PacketsOf(output, videoPID), len(tstest.PacketsOf(damaged, videoPID))+1)
		})
	}
}

func TestTransformer_SplitAtEndOfPES(t *testing.T) {
	t.Parallel()

	input, _, _ := emptyContinuationStream()
	var units []*ts.Unit
	output, err := transform(input, ts.Config{
		MaxUnitBytes: splitAtEnd,
		Select: selectPID(videoPID, ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error {
			units = append(units, u)
			return e.Replace(u, samePES(u))
		})),
	})
	assert.NoError(t, err)
	assert.True(t, bytes.Equal(input, output))

	// A PES packet that ends exactly at the cut has no continuation.
	if assert.Len(t, units, 4) {
		for i, u := range units {
			assert.False(t, u.Continuation, "unit %d", i)
			assert.False(t, u.Damaged(), "unit %d", i)
			// The first PES packet needs one more packet because of its
			// random_access_indicator.
			packets := 3
			if i == 0 {
				packets = 4
			}
			assert.Equal(t, packets, u.Packets(), "unit %d", i)
			assert.Equal(t, ts.CloseSplit, u.Closed, "unit %d", i)
			assert.Equal(t, videoPES(i, exactVideoSize).Payload, u.Payload, "unit %d", i)
		}
	}
}

func TestTransformer_ReplaceContinuation(t *testing.T) {
	t.Parallel()

	input := buildStream(streamOptions{frames: 6})

	testcases := []struct {
		name string
		// edit changes the payload of a piece.
		edit func(payload []byte) []byte
		// identical expects the output to equal the input byte for byte.
		identical bool
	}{
		{name: "unchanged pieces", edit: func(payload []byte) []byte { return payload }, identical: true},
		{name: "shorter pieces", edit: func(payload []byte) []byte { return payload[:len(payload)/2] }},
		{name: "longer pieces", edit: func(payload []byte) []byte { return append(append([]byte{}, payload...), payload...) }},
		{name: "empty continuations", edit: func(payload []byte) []byte { return nil }},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// want collects, per PES packet, what the continuations add.
			var want [][]byte
			continuations := 0
			output, err := transform(input, ts.Config{
				MaxUnitBytes: 250,
				Select: selectPID(audioPID, ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error {
					pes := samePES(u)
					if !u.Continuation {
						want = append(want, append([]byte{}, u.Payload...))
						return e.Replace(u, pes)
					}
					continuations++
					pes.Payload = tc.edit(pes.Payload)
					want[len(want)-1] = append(want[len(want)-1], pes.Payload...)
					return e.Replace(u, pes)
				})),
			})
			assert.NoError(t, err)
			assert.Positive(t, continuations)
			if tc.identical {
				assert.True(t, bytes.Equal(input, output))
			}

			// No PES packet is started for a continuation: the output has
			// the same PES packets with the same headers.
			assert.Empty(t, tstest.ContinuityErrors(output))
			units, err := tstest.UnitsOf(output, audioPID)
			assert.NoError(t, err)
			if assert.Len(t, units, 6) {
				for i, u := range units {
					assert.Equal(t, audioPES(i).Header.PTS, u.Header.PTS, "unit %d", i)
					assert.True(t, bytes.Equal(want[i], u.Payload), "unit %d", i)
				}
			}
			assert.True(t, bytes.Equal(tstest.WithoutPID(input, audioPID), tstest.WithoutPID(output, audioPID)))
		})
	}
}

func TestAppendPackets_Continuation(t *testing.T) {
	t.Parallel()

	head := ts.PES{Header: audioPES(0).Header, Payload: pattern(1, 100)}
	more := ts.PES{Continuation: true, Payload: pattern(2, 300)}
	// The header and the raw header of a continuation are ignored.
	more.Header.StreamID, more.RawHeader = 0xE0, []byte{1, 2, 3}

	testcases := []struct {
		name string
		pes  []ts.PES
		// wantStarts is payload_unit_start_indicator of every packet.
		wantStarts []bool
		// wantDeclared is the payload length declared by each PES header.
		wantDeclared []int
		wantPayload  []byte
	}{
		{
			name:         "continuation behind its PES packet",
			pes:          []ts.PES{head, more},
			wantStarts:   []bool{true, false, false},
			wantDeclared: []int{400},
			wantPayload:  append(pattern(1, 100), pattern(2, 300)...),
		},
		{
			name:        "continuation alone",
			pes:         []ts.PES{more},
			wantStarts:  []bool{false, false},
			wantPayload: pattern(2, 300),
		},
		{
			name:         "empty continuation writes nothing",
			pes:          []ts.PES{head, {Continuation: true}},
			wantStarts:   []bool{true},
			wantDeclared: []int{100},
			wantPayload:  pattern(1, 100),
		},
		{
			name:         "continuations count for the PES packet they follow",
			pes:          []ts.PES{head, more, head, more, more},
			wantStarts:   []bool{true, false, false, true, false, false, false, false},
			wantDeclared: []int{400, 700},
			wantPayload:  bytes.Join([][]byte{pattern(1, 100), pattern(2, 300), pattern(1, 100), pattern(2, 300), pattern(2, 300)}, nil),
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			data, next, err := ts.AppendPackets(nil, audioPID, 5, tc.pes...)
			assert.NoError(t, err)
			assert.Equal(t, len(tc.wantStarts), ts.PacketCount(tc.pes...))
			assert.Equal(t, uint8(5+len(tc.wantStarts))&0x0F, next)

			var starts []bool
			var declared []int
			var payload []byte
			for i, packet := range tstest.Split(data) {
				p := ts.ParsePacket(packet)
				assert.Equal(t, audioPID, p.PID)
				assert.Equal(t, uint8(5+i)&0x0F, p.CC)
				starts = append(starts, p.PUSI)
				body := packet[p.PayloadOffset:]
				if p.PUSI {
					_, headerLen, payloadLen, err := ts.ParsePESHeader(body)
					assert.NoError(t, err)
					declared = append(declared, payloadLen)
					body = body[headerLen:]
				}
				payload = append(payload, body...)
			}
			assert.Equal(t, tc.wantStarts, starts)
			assert.Equal(t, tc.wantDeclared, declared)
			assert.True(t, bytes.Equal(tc.wantPayload, payload))
		})
	}
}
