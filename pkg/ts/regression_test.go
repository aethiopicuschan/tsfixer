package ts_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

func TestTransformer_ShiftSurvivesReselect(t *testing.T) {
	t.Parallel()

	extra := ts.PES{Header: audioPES(50).Header, Payload: pattern(50, 300)}
	// Phases of the stream: each lists the stream_type of the audio PID in
	// the PMT (0 if it is not listed) and the number of audio PES packets.
	type phase struct {
		streamType uint8
		frames     int
	}
	build := func(phases []phase) []byte {
		b := tstest.NewBuilder()
		frame := 0
		for version, ph := range phases {
			program := ts.Program{Number: 1, PMTPID: pmtPID, PCRPID: pcrPID, Version: uint8(version), Streams: []ts.Stream{{PID: videoPID, Type: ts.StreamTypeMPEG2Video}}}
			if ph.streamType != 0 {
				program.Streams = append(program.Streams, ts.Stream{PID: audioPID, Type: ph.streamType})
			}
			b.AddProgram(program).PSI()
			for range ph.frames {
				b.PCR(pcrPID, ts.PCR(27000000+900900*frame))
				b.PES(videoPID, videoPES(frame, 500))
				b.PES(audioPID, audioPES(frame))
				frame++
			}
		}
		b.Null(1)
		return b.Bytes()
	}

	testcases := []struct {
		name   string
		phases []phase
		// atFlush adds the PES packet when the handler is flushed instead
		// of in front of its third unit.
		atFlush bool
		// markLoss leaves a visible loss behind the added PES packet.
		markLoss bool
		// hold makes the video handler retain everything, so that the
		// packets of the audio PID wait in the queue.
		hold bool
	}{
		{name: "PID leaves the PMT", phases: []phase{{ts.StreamTypeAACADTS, 4}, {0, 4}}},
		{name: "PID leaves the PMT while packets are queued", phases: []phase{{ts.StreamTypeAACADTS, 4}, {0, 4}}, hold: true},
		{name: "stream_type changes", phases: []phase{{ts.StreamTypeAACADTS, 4}, {ts.StreamTypePrivatePES, 4}}},
		{name: "PID leaves and returns", phases: []phase{{ts.StreamTypeAACADTS, 4}, {0, 3}, {ts.StreamTypeAACADTS, 4}}},
		{name: "PID leaves and returns while packets are queued", phases: []phase{{ts.StreamTypeAACADTS, 4}, {0, 3}, {ts.StreamTypeAACADTS, 4}}, hold: true},
		{name: "packets added by the last flush", phases: []phase{{ts.StreamTypeAACADTS, 4}, {0, 4}}, atFlush: true},
		{name: "packets added by the last flush before a new type", phases: []phase{{ts.StreamTypeAACADTS, 4}, {ts.StreamTypePrivatePES, 4}}, atFlush: true},
		{name: "loss marked before the PID leaves", phases: []phase{{ts.StreamTypeAACADTS, 4}, {0, 4}}, atFlush: true, markLoss: true},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			input := build(tc.phases)
			assert.Empty(t, tstest.ContinuityErrors(input))

			added := 0
			newHandler := func() ts.Handler {
				units := 0
				return handler{
					unit: func(u *ts.Unit, e *ts.Emitter) error {
						units++
						if units == 3 && !tc.atFlush && added == 0 {
							added++
							if err := e.InsertBefore(u, extra); err != nil {
								return err
							}
						}
						return e.Keep(u)
					},
					flush: func(e *ts.Emitter, reason ts.FlushReason) error {
						if !tc.atFlush || added > 0 || reason != ts.FlushReselect {
							return nil
						}
						added++
						if tc.markLoss {
							e.MarkLoss()
						}
						return e.Append(extra)
					},
				}
			}
			output, err := transform(input, ts.Config{Select: func(program ts.Program, stream ts.Stream) ts.Handler {
				switch {
				case stream.PID == audioPID:
					return newHandler()
				case tc.hold:
					return handler{}
				}
				return nil
			}})
			assert.NoError(t, err)
			assert.Equal(t, 1, added)

			// The tool must not leave a counter jump in a clean stream.
			losses := tstest.ContinuityErrors(output)
			if tc.markLoss {
				assert.Len(t, losses, 1)
			} else {
				assert.Empty(t, losses)
			}
			assert.True(t, bytes.Equal(tstest.WithoutPID(input, audioPID), tstest.WithoutPID(output, audioPID)))
			inputPackets, outputPackets := tstest.PacketsOf(input, audioPID), tstest.PacketsOf(output, audioPID)
			assert.Len(t, outputPackets, len(inputPackets)+ts.PacketCount(extra))
			// Apart from the counter, the original packets are untouched.
			var payloads [][]byte
			for _, index := range outputPackets {
				payloads = append(payloads, output[index*ts.PacketSize+4:(index+1)*ts.PacketSize])
			}
			for _, index := range inputPackets {
				assert.Contains(t, payloads, input[index*ts.PacketSize+4:(index+1)*ts.PacketSize])
			}
		})
	}
}

func TestTransformer_RepeatedPackets(t *testing.T) {
	t.Parallel()

	// One video PES packet whose third packet carries a PCR, followed by a
	// second one that closes it.
	build := func(discontinuity bool) (data []byte, index int) {
		b := tstest.NewBuilder().AddProgram(ts.Program{Number: 1, PMTPID: pmtPID, PCRPID: videoPID, Streams: []ts.Stream{{PID: videoPID, Type: ts.StreamTypeMPEG2Video}}})
		b.PSI()
		first, _ := b.PESWithPCR(videoPID, videoPES(0, 1000), map[int]ts.PCR{0: 27000000, 2: 27001000})
		b.PES(videoPID, videoPES(1, 1000))
		b.Null(1)
		data, index = b.Bytes(), first+2
		if discontinuity {
			data[index*ts.PacketSize+5] |= 0x80
		}
		return
	}
	repeat := func(data []byte, index int, copies int) []byte {
		for range copies {
			data = tstest.Duplicate(data, index)
		}
		return data
	}

	testcases := []struct {
		name          string
		discontinuity bool
		copies        int
	}{
		{name: "one duplicate", copies: 1},
		{name: "duplicate of a packet with discontinuity_indicator", discontinuity: true, copies: 1},
		{name: "two copies", copies: 2},
		{name: "two copies of a packet with discontinuity_indicator", discontinuity: true, copies: 2},
		{name: "five copies", copies: 5},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			clean, index := build(tc.discontinuity)
			input := repeat(clean, index, tc.copies)

			var losses []ts.Loss
			keep := &tstest.KeepAll{}
			output, err := transform(input, ts.Config{
				Select: selectPID(videoPID, keep),
				OnLoss: func(loss ts.Loss) { losses = append(losses, loss) },
			})
			assert.NoError(t, err)
			assert.True(t, bytes.Equal(input, output))
			assert.Empty(t, losses)

			// The repeated bytes are not elementary stream data.
			if assert.Len(t, keep.Units, 2) {
				u := keep.Units[0]
				assert.Equal(t, videoPES(0, 1000).Payload, u.Payload)
				assert.False(t, u.Damaged())
				assert.Empty(t, u.Gaps)
				assert.Equal(t, tc.discontinuity, u.Discontinuity)
				assert.Len(t, tstest.PacketsOf(clean, videoPID), u.Packets()+keep.Units[1].Packets()-tc.copies)
			}

			// A rewrite leaves no copy behind and stays continuous.
			output, err = transform(input, ts.Config{Select: selectPID(videoPID, ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error {
				return e.Replace(u, samePES(u))
			}))})
			assert.NoError(t, err)
			assert.Empty(t, tstest.ContinuityErrors(output))
			es, err := tstest.ES(output, videoPID)
			assert.NoError(t, err)
			assert.True(t, bytes.Equal(append(videoPES(0, 1000).Payload, videoPES(1, 1000).Payload...), es))
		})
	}
}

func TestContinuityErrors_Duplicates(t *testing.T) {
	t.Parallel()

	b := tstest.NewBuilder()
	first, _ := b.PESWithPCR(videoPID, videoPES(0, 1000), map[int]ts.PCR{2: 27001000})
	clean := b.Bytes()
	flagged := b.Bytes()
	flagged[(first+2)*ts.PacketSize+5] |= 0x80

	testcases := []struct {
		name  string
		input []byte
		want  []ts.Loss
	}{
		{name: "one duplicate is legal", input: tstest.Duplicate(clean, first+2)},
		{name: "duplicate of a packet with discontinuity_indicator is legal", input: tstest.Duplicate(flagged, first+2)},
		{
			name:  "a second copy with discontinuity_indicator is excused by the flag",
			input: tstest.Duplicate(tstest.Duplicate(flagged, first+2), first+2),
		},
		{
			name:  "a second copy without discontinuity_indicator is an error",
			input: tstest.Duplicate(tstest.Duplicate(clean, first+2), first+2),
			want:  []ts.Loss{{PID: videoPID, InputOffset: int64(first+4) * ts.PacketSize, Packets: 15, Cause: ts.CauseContinuity}},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tstest.ContinuityErrors(tc.input))
		})
	}
}

func TestTransformer_FalseSyncAfterCut(t *testing.T) {
	t.Parallel()

	input := buildStream(streamOptions{frames: 8})
	spans := tstest.Spans(input, videoPID)
	// The cut starts in the sixth packet of the video PES packet number 3
	// and ends in the next packet.
	var cut tstest.Span
	for _, span := range spans {
		if span.PES == 3 && span.Offset > 0 && cut.Packet == 0 {
			if span.Offset > 5*184-40 {
				cut = span
			}
		}
	}
	const cutLen = 100
	start := cut.Packet*ts.PacketSize + 50
	// after is the input offset at which the reader looks for the next sync
	// byte once it consumed the spliced packet.
	after := (cut.Packet+1)*ts.PacketSize + cutLen

	testcases := []struct {
		name string
		// garbage is written at after, where no packet starts.
		garbage []byte
		// lost is the number of video packets whose payload must be missing.
		lost int
	}{
		{name: "no sync byte behind the spliced packet", garbage: []byte{0x00}, lost: 2},
		{name: "garbage on an unknown PID", garbage: []byte{0x47, 0x1E, 0x00, 0x10}, lost: 3},
		{name: "garbage with a transport error", garbage: []byte{0x47, 0x9E, 0x00, 0x10}, lost: 3},
		{name: "garbage on the same PID", garbage: []byte{0x47, byte(videoPID >> 8), byte(videoPID & 0xFF), 0x1B}, lost: 3},
		{name: "garbage on another PID with a counter jump", garbage: []byte{0x47, byte(dataPID >> 8), byte(dataPID & 0xFF), 0x19}, lost: 3},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			prepared := append([]byte{}, input...)
			copy(prepared[after:], tc.garbage)
			if tc.garbage[0] == ts.SyncByte {
				// No sync byte behind the garbage packet.
				prepared[after+ts.PacketSize] = 0x00
			}
			damaged := tstest.CutBytes(prepared, start, cutLen)

			// The reference loses the same packets as whole packets.
			want, err := tstest.UnitsOf(tstest.DropRange(input, cut.Packet, cut.Packet+tc.lost), videoPID)
			assert.NoError(t, err)
			got, err := tstest.UnitsOf(damaged, videoPID)
			assert.NoError(t, err)
			if !assert.Len(t, got, len(want)) {
				return
			}
			for i := range want {
				assert.True(t, bytes.Equal(want[i].Payload, got[i].Payload), "unit %d", i)
				if assert.Len(t, got[i].Gaps, len(want[i].Gaps), "unit %d", i) && len(want[i].Gaps) > 0 {
					assert.Equal(t, 3, i)
					assert.Equal(t, cut.Offset, got[i].Gaps[0].Offset)
					assert.NotZero(t, got[i].Gaps[0].Cause&ts.CauseSync)
					// Everything in front of the gap is intact.
					assert.Equal(t, videoPES(3, 3000).Payload[:cut.Offset], got[i].Payload[:cut.Offset])
				}
			}

			// The audio packet in front of a cut is not taken back with it.
			audio, err := tstest.UnitsOf(damaged, audioPID)
			assert.NoError(t, err)
			for i, u := range audio {
				assert.False(t, u.Damaged(), "unit %d", i)
				assert.Equal(t, audioPES(i).Payload, u.Payload, "unit %d", i)
			}
		})
	}
}
