package ts_test

import (
	"bytes"
	"errors"
	"io"
	"runtime"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

func TestTransformer_Identity(t *testing.T) {
	t.Parallel()

	plain := buildStream(streamOptions{frames: 12})
	firstVideo := tstest.PacketsOf(plain, videoPID)[0]

	testcases := []struct {
		name   string
		input  []byte
		config ts.Config
	}{
		{name: "PCR on its own PID", input: plain, config: ts.Config{Select: selectMedia()}},
		{name: "interleaved packets", input: buildStream(streamOptions{frames: 12, interleave: true}), config: ts.Config{Select: selectMedia()}},
		{name: "PCR on the video PID", input: buildStream(streamOptions{frames: 12, pcrOnVideo: true}), config: ts.Config{Select: selectMedia()}},
		{name: "two programs", input: buildStream(streamOptions{frames: 12, secondProgram: true, interleave: true}), config: ts.Config{Select: selectMedia()}},
		{name: "PMT version change", input: buildStream(streamOptions{frames: 12, versionChange: true}), config: ts.Config{Select: selectMedia()}},
		{name: "starts and ends in the middle of a PES packet", input: tstest.DropRange(plain, firstVideo, firstVideo+3)[:len(plain)-20*ts.PacketSize], config: ts.Config{Select: selectMedia()}},
		{name: "starts before the first PMT", input: tstest.DropRange(plain, 0, 2), config: ts.Config{Select: selectMedia()}},
		{name: "nothing selected", input: plain, config: ts.Config{}},
		{name: "no PSI at all", input: tstest.WithoutPID(plain, ts.PIDPAT, pmtPID), config: ts.Config{Select: selectMedia()}},
		{name: "tiny lookahead", input: plain, config: ts.Config{Select: selectMedia(), MaxPendingPackets: 3}},
		{name: "tiny units", input: plain, config: ts.Config{Select: selectMedia(), MaxUnitBytes: 500}},
		{name: "empty", input: []byte{}, config: ts.Config{Select: selectMedia()}},
		{
			name:  "handler that never emits",
			input: plain,
			config: ts.Config{Select: func(ts.Program, ts.Stream) ts.Handler {
				return handler{}
			}},
		},
		{
			name:  "handler that emits one unit late",
			input: buildStream(streamOptions{frames: 12, interleave: true}),
			config: ts.Config{Select: func(program ts.Program, stream ts.Stream) ts.Handler {
				var held *ts.Unit
				return handler{
					unit: func(u *ts.Unit, e *ts.Emitter) (err error) {
						if held != nil {
							err = e.Keep(held)
						}
						held = u
						return
					},
				}
			}},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Read with a large buffer.
			output, err := transform(tc.input, tc.config)
			assert.NoError(t, err)
			assert.True(t, bytes.Equal(tc.input, output), "io.ReadAll output differs")

			// io.Copy uses WriteTo.
			var buffer bytes.Buffer
			n, err := io.Copy(&buffer, ts.NewTransformer(bytes.NewReader(tc.input), tc.config))
			assert.NoError(t, err)
			assert.Equal(t, int64(len(tc.input)), n)
			assert.True(t, bytes.Equal(tc.input, buffer.Bytes()), "io.Copy output differs")

			// Awkward readers on both sides.
			output, err = io.ReadAll(iotest.OneByteReader(ts.NewTransformer(iotest.HalfReader(bytes.NewReader(tc.input)), tc.config)))
			assert.NoError(t, err)
			assert.True(t, bytes.Equal(tc.input, output), "one byte reader output differs")

			// Two chained transformers, as with a video fixer feeding an audio fixer.
			output, err = io.ReadAll(ts.NewTransformer(ts.NewTransformer(bytes.NewReader(tc.input), tc.config), tc.config))
			assert.NoError(t, err)
			assert.True(t, bytes.Equal(tc.input, output), "chained output differs")
		})
	}
}

func TestTransformer_ReplaceWithSameContentIsIdentity(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name    string
		options streamOptions
		config  ts.Config
		// rebuild writes the PES headers from Unit.Header instead of Unit.RawHeader.
		rebuild bool
	}{
		{name: "PCR on its own PID", options: streamOptions{frames: 12, interleave: true}},
		{name: "PCR on the video PID", options: streamOptions{frames: 12, pcrOnVideo: true}},
		{name: "two programs", options: streamOptions{frames: 12, secondProgram: true}},
		{name: "split units", options: streamOptions{frames: 12, interleave: true}, config: ts.Config{MaxUnitBytes: 250}},
		{name: "split units with rebuilt headers", options: streamOptions{frames: 12}, config: ts.Config{MaxUnitBytes: 250}, rebuild: true},
		{name: "split units with PCR on the video PID", options: streamOptions{frames: 12, pcrOnVideo: true}, config: ts.Config{MaxUnitBytes: 400}},
		{name: "units split at the end of the PES packet", options: streamOptions{frames: 12, videoSize: 3*184 - 19}, config: ts.Config{MaxUnitBytes: 3*184 - 1}},
		{name: "units split under pressure", options: streamOptions{frames: 12, interleave: true}, config: ts.Config{MaxPendingPackets: 2}},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			input := buildStream(tc.options)
			config := tc.config
			split := false
			config.Select = func(program ts.Program, stream ts.Stream) ts.Handler {
				if stream.Type == ts.StreamTypePrivatePES {
					return nil
				}
				return ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error {
					split = split || u.Continuation
					pes := samePES(u)
					if tc.rebuild {
						pes.RawHeader = nil
					}
					return e.Replace(u, pes)
				})
			}
			output, err := transform(input, config)
			assert.NoError(t, err)
			assert.True(t, bytes.Equal(input, output))
			assert.Equal(t, tc.config.MaxUnitBytes+tc.config.MaxPendingPackets > 0, split)
		})
	}
}

func TestTransformer_Units(t *testing.T) {
	t.Parallel()

	input := buildStream(streamOptions{frames: 6, pcrOnVideo: true})
	video, err := tstest.UnitsOf(input, videoPID)
	assert.NoError(t, err)
	audio, err := tstest.Demux(input, ts.StreamTypeAACADTS)
	assert.NoError(t, err)
	data, err := tstest.UnitsOf(input, dataPID)
	assert.NoError(t, err)

	if assert.Len(t, video, 6) && assert.Len(t, audio[audioPID], 6) && assert.Len(t, data, 6) {
		for i, u := range video {
			want := videoPES(i, 3000)
			assert.Equal(t, want.Header, u.Header)
			assert.Equal(t, want.Payload, u.Payload)
			assert.Equal(t, want.RandomAccess, u.RandomAccess)
			assert.Equal(t, -1, u.DeclaredLength)
			assert.Len(t, u.RawHeader, 19)
			assert.Equal(t, ts.PCR(27000000+900900*i), u.PCR)
			assert.Equal(t, u.InputOffset, u.PCRInputOffset)
			assert.Equal(t, ts.Stream{PID: videoPID, Type: ts.StreamTypeMPEG2Video, Descriptors: []byte{}}, u.Stream)
			assert.False(t, u.Damaged())
			assert.False(t, u.GapBefore())
			assert.True(t, u.Emitted())
			assert.Equal(t, len(tstest.PacketsOf(input, videoPID))/6, u.Packets())
			assert.Equal(t, [][]byte{u.Payload}, u.Segments())
			assert.Empty(t, u.Boundaries())
			wantClosed := ts.CloseNextStart
			if i == 5 {
				wantClosed = ts.CloseEndOfStream
			}
			assert.Equal(t, wantClosed, u.Closed)
		}
		for i, u := range audio[audioPID] {
			want := audioPES(i)
			assert.Equal(t, want.Header, u.Header)
			assert.Equal(t, want.Payload, u.Payload)
			assert.Equal(t, 600, u.DeclaredLength)
			assert.False(t, u.Damaged())
		}
		for i, u := range data {
			assert.Equal(t, uint8(0xBF), u.Header.StreamID)
			assert.Equal(t, ts.NoTimestamp, u.Header.PTS)
			assert.Equal(t, pattern(2000+i, 40), u.Payload)
			assert.Len(t, u.RawHeader, 6)
		}
	}
}

func TestTransformer_Damage(t *testing.T) {
	t.Parallel()

	input := buildStream(streamOptions{frames: 8, videoSize: 6000, interleave: true})
	videoSpans := tstest.Spans(input, videoPID)
	audioSpans := tstest.Spans(input, audioPID)
	// span returns the n-th packet of PES packet number pes.
	span := func(spans []tstest.Span, pes int, n int) tstest.Span {
		for _, s := range spans {
			if s.PES == pes {
				if n == 0 {
					return s
				}
				n--
			}
		}
		panic("no such span")
	}
	count := func(spans []tstest.Span, pes int) int {
		n := 0
		for _, s := range spans {
			if s.PES == pes {
				n++
			}
		}
		return n
	}
	video := func(i int) []byte { return videoPES(i, 6000).Payload }
	audio := func(i int) []byte { return audioPES(i).Payload }
	cut := func(payload []byte, s tstest.Span) []byte {
		return append(append([]byte{}, payload[:s.Offset]...), payload[s.Offset+s.Len:]...)
	}
	lastVideo := count(videoSpans, 2) - 1

	// A stream in which the video counter jumps legitimately at PES packet 5,
	// whose first packet has an adaptation field.
	discontinuous := append([]byte{}, input...)
	for _, s := range videoSpans {
		if s.PES >= 5 {
			discontinuous[s.Packet*ts.PacketSize+3] = discontinuous[s.Packet*ts.PacketSize+3]&0xF0 | (discontinuous[s.Packet*ts.PacketSize+3]+5)&0x0F
		}
	}
	undeclared, _ := tstest.UnitsOf(discontinuous, videoPID)
	discontinuous[span(videoSpans, 5, 0).Packet*ts.PacketSize+5] |= 0x80

	// Sixteen consecutive video packets and one audio packet in between vanish.
	sixteen := tstest.PacketsOf(input, videoPID)
	first16 := 0
	for i, index := range sixteen {
		if index == span(videoSpans, 2, 5).Packet {
			first16 = i
		}
	}
	sixteen = sixteen[first16 : first16+16]
	audioBetween := -1
	for _, s := range audioSpans {
		if s.Packet > sixteen[0] && s.Packet < sixteen[15] {
			audioBetween = s.Packet
		}
	}

	testcases := []struct {
		name  string
		input []byte
		pid   uint16
		// check inspects the units of pid.
		check func(t *testing.T, units []*ts.Unit)
	}{
		{
			name:  "packet lost in the middle of a unit",
			input: tstest.Drop(input, span(videoSpans, 2, 4).Packet),
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				s := span(videoSpans, 2, 4)
				u := units[2]
				assert.Equal(t, cut(video(2), s), u.Payload)
				if assert.Len(t, u.Gaps, 1) {
					assert.Equal(t, s.Offset, u.Gaps[0].Offset)
					assert.Equal(t, 1, u.Gaps[0].Packets)
					assert.Equal(t, ts.CauseContinuity, u.Gaps[0].Cause)
					assert.Equal(t, int64(s.Packet)*ts.PacketSize, u.Gaps[0].InputOffset)
				}
				assert.True(t, u.Damaged())
				assert.False(t, u.HeaderLost)
				assert.Equal(t, [][]byte{video(2)[:s.Offset], video(2)[s.Offset+s.Len:]}, u.Segments())
				assert.Equal(t, []int{s.Offset}, u.Boundaries())
				assert.False(t, units[1].Damaged())
				assert.False(t, units[3].Damaged())
				assert.Equal(t, 0, units[3].LostBefore)
			},
		},
		{
			name:  "three packets lost in a row",
			input: tstest.Drop(input, span(videoSpans, 2, 4).Packet, span(videoSpans, 2, 5).Packet, span(videoSpans, 2, 6).Packet),
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				if assert.Len(t, units[2].Gaps, 1) {
					assert.Equal(t, span(videoSpans, 2, 4).Offset, units[2].Gaps[0].Offset)
					assert.Equal(t, 3, units[2].Gaps[0].Packets)
				}
			},
		},
		{
			name:  "two separate losses in one unit",
			input: tstest.Drop(input, span(videoSpans, 2, 4).Packet, span(videoSpans, 2, 9).Packet),
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				if assert.Len(t, units[2].Gaps, 2) {
					assert.Equal(t, span(videoSpans, 2, 4).Offset, units[2].Gaps[0].Offset)
					assert.Equal(t, span(videoSpans, 2, 9).Offset-span(videoSpans, 2, 4).Len, units[2].Gaps[1].Offset)
					assert.Len(t, units[2].Segments(), 3)
				}
			},
		},
		{
			name:  "packet with the PES header lost on unbounded video",
			input: tstest.Drop(input, span(videoSpans, 3, 0).Packet),
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				if !assert.Len(t, units, 7) {
					return
				}
				u := units[2]
				assert.Equal(t, append(video(2), video(3)[span(videoSpans, 3, 0).Len:]...), u.Payload)
				if assert.Len(t, u.Gaps, 1) {
					assert.Equal(t, 6000, u.Gaps[0].Offset)
				}
				assert.False(t, u.Overrun())
				assert.Equal(t, videoPES(4, 6000).Header, units[3].Header)
			},
		},
		{
			name:  "packet with the PES header lost on bounded audio",
			input: tstest.Drop(input, span(audioSpans, 3, 0).Packet),
			pid:   audioPID,
			check: func(t *testing.T, units []*ts.Unit) {
				if !assert.Len(t, units, 7) {
					return
				}
				u := units[2]
				assert.Equal(t, append(audio(2), audio(3)[span(audioSpans, 3, 0).Len:]...), u.Payload)
				assert.True(t, u.Overrun())
				assert.False(t, u.Truncated())
				assert.True(t, u.Damaged())
			},
		},
		{
			name:  "last packet of a unit lost",
			input: tstest.Drop(input, span(videoSpans, 2, lastVideo).Packet),
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				s := span(videoSpans, 2, lastVideo)
				u := units[2]
				assert.Equal(t, video(2)[:s.Offset], u.Payload)
				if assert.Len(t, u.Gaps, 1) {
					assert.Equal(t, len(u.Payload), u.Gaps[0].Offset)
				}
				assert.Equal(t, 1, units[3].LostBefore)
				assert.True(t, units[3].GapBefore())
				assert.False(t, units[3].Damaged())
				assert.Equal(t, video(3), units[3].Payload)
			},
		},
		{
			name:  "last packet of a bounded unit lost",
			input: tstest.Drop(input, span(audioSpans, 2, count(audioSpans, 2)-1).Packet),
			pid:   audioPID,
			check: func(t *testing.T, units []*ts.Unit) {
				assert.True(t, units[2].Truncated())
				assert.False(t, units[2].Overrun())
				assert.Equal(t, 1, units[3].LostBefore)
			},
		},
		{
			name:  "whole PES packets lost",
			input: tstest.DropRange(input, span(videoSpans, 2, 0).Packet, span(videoSpans, 4, 0).Packet),
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				if !assert.Len(t, units, 6) {
					return
				}
				assert.Equal(t, video(1), units[1].Payload)
				assert.Equal(t, video(4), units[2].Payload)
				// Two PES packets of 33 packets each are gone: 66 mod 16 is 2.
				assert.Equal(t, (2*count(videoSpans, 2))%16, units[2].LostBefore)
				assert.False(t, units[2].Damaged())
				if assert.Len(t, units[1].Gaps, 1) {
					assert.Equal(t, 6000, units[1].Gaps[0].Offset)
				}
				assert.Equal(t, int64(6006), units[2].Header.DecodeTime().Sub(units[1].Header.DecodeTime())-3003)
			},
		},
		{
			name:  "first packet of the header split away",
			input: tstest.Drop(input, span(videoSpans, 0, 1).Packet),
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				assert.False(t, units[0].HeaderLost)
				if assert.Len(t, units[0].Gaps, 1) {
					assert.Equal(t, span(videoSpans, 0, 1).Offset, units[0].Gaps[0].Offset)
				}
			},
		},
		{
			name:  "sixteen packets lost on one PID are invisible but suspect",
			input: tstest.Drop(input, append([]int{audioBetween}, sixteen...)...),
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				u := units[2]
				assert.Empty(t, u.Gaps)
				assert.False(t, u.Damaged())
				assert.Less(t, len(u.Payload), 6000)
				if assert.Len(t, u.Suspects, 1) {
					assert.Equal(t, ts.CauseContinuity, u.Suspects[0].Cause)
					assert.GreaterOrEqual(t, u.Suspects[0].Offset, span(videoSpans, 2, 5).Offset)
					assert.Equal(t, []int{u.Suspects[0].Offset}, u.Boundaries())
				}
			},
		},
		{
			name:  "scrambled packet",
			input: tstest.Scramble(input, span(videoSpans, 2, 4).Packet),
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				s := span(videoSpans, 2, 4)
				assert.Equal(t, cut(video(2), s), units[2].Payload)
				if assert.Len(t, units[2].Gaps, 1) {
					assert.Equal(t, ts.Gap{Offset: s.Offset, Packets: 1, Cause: ts.CauseScrambled, InputOffset: int64(s.Packet) * ts.PacketSize}, units[2].Gaps[0])
				}
			},
		},
		{
			name:  "scrambled PES start",
			input: tstest.Scramble(input, span(videoSpans, 2, 0).Packet),
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				u := units[2]
				assert.True(t, u.HeaderLost)
				assert.Equal(t, ts.NoTimestamp, u.Header.PTS)
				assert.Equal(t, ts.NoTimestamp, u.Header.DecodeTime())
				assert.Nil(t, u.RawHeader)
				assert.Equal(t, video(2)[span(videoSpans, 2, 0).Len:], u.Payload)
				assert.True(t, u.Damaged())
			},
		},
		{
			name:  "transport error indicator",
			input: tstest.SetTEI(input, span(videoSpans, 2, 4).Packet),
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				s := span(videoSpans, 2, 4)
				u := units[2]
				assert.Equal(t, cut(video(2), s), u.Payload)
				if assert.Len(t, u.Gaps, 1) {
					assert.Equal(t, s.Offset, u.Gaps[0].Offset)
					assert.Equal(t, 1, u.Gaps[0].Packets)
					assert.Equal(t, ts.CauseContinuity|ts.CauseTransportError, u.Gaps[0].Cause)
				}
				assert.Equal(t, count(videoSpans, 2), u.Packets())
			},
		},
		{
			name:  "invalid adaptation field is treated like a transport error",
			input: tstest.Corrupt(input, span(videoSpans, 2, 4).Packet, 3, 1),
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				if assert.Len(t, units[2].Gaps, 1) {
					assert.Equal(t, ts.CauseContinuity|ts.CauseTransportError, units[2].Gaps[0].Cause)
				}
			},
		},
		{
			name:  "transport error on another PID is a suspect",
			input: tstest.SetTEI(input, audioBetween),
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				u := units[2]
				assert.False(t, u.Damaged())
				assert.Equal(t, video(2), u.Payload)
				// Once for the packet itself and once for the counter jump it causes.
				if assert.Len(t, u.Suspects, 2) {
					assert.Equal(t, ts.CauseTransportError, u.Suspects[0].Cause)
					assert.Equal(t, ts.CauseContinuity, u.Suspects[1].Cause)
					assert.Less(t, u.Suspects[0].Offset, u.Suspects[1].Offset)
				}
			},
		},
		{
			name:  "duplicate packet",
			input: tstest.Duplicate(input, span(videoSpans, 2, 4).Packet),
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				assert.False(t, units[2].Damaged())
				assert.Equal(t, video(2), units[2].Payload)
				assert.Equal(t, count(videoSpans, 2)+1, units[2].Packets())
			},
		},
		{
			name:  "duplicate of a PES start does not start a unit",
			input: tstest.Duplicate(input, span(videoSpans, 2, 0).Packet),
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				assert.Len(t, units, 8)
				assert.False(t, units[2].Damaged())
				assert.Equal(t, video(2), units[2].Payload)
			},
		},
		{
			name:  "packet repeated twice is not new data",
			input: tstest.Duplicate(tstest.Duplicate(input, span(videoSpans, 2, 4).Packet), span(videoSpans, 2, 4).Packet),
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				assert.Len(t, units, 8)
				assert.False(t, units[2].Damaged())
				assert.Equal(t, video(2), units[2].Payload)
				assert.Equal(t, count(videoSpans, 2)+2, units[2].Packets())
			},
		},
		{
			name:  "counter jump without discontinuity_indicator",
			input: nil,
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				assert.Equal(t, 5, undeclared[5].LostBefore)
			},
		},
		{
			name:  "counter jump with discontinuity_indicator",
			input: discontinuous,
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				for i, u := range units {
					assert.False(t, u.Damaged())
					assert.Equal(t, 0, u.LostBefore)
					assert.Equal(t, i == 5, u.Discontinuity)
				}
			},
		},
		{
			name:  "bytes cut inside a packet",
			input: tstest.CutBytes(input, span(videoSpans, 2, 4).Packet*ts.PacketSize+60, 100),
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				s := span(videoSpans, 2, 4)
				u := units[2]
				if assert.NotEmpty(t, u.Gaps) {
					assert.Equal(t, s.Offset, u.Gaps[0].Offset)
					assert.NotZero(t, u.Gaps[0].Cause&ts.CauseSync)
				}
				assert.Equal(t, video(2)[:s.Offset], u.Payload[:s.Offset])
				assert.True(t, bytes.HasSuffix(video(2), u.Payload[s.Offset:]))
			},
		},
		{
			name:  "stream cut at the end is not damage",
			input: input[:(span(videoSpans, 7, 9).Packet)*ts.PacketSize+90],
			pid:   videoPID,
			check: func(t *testing.T, units []*ts.Unit) {
				u := units[7]
				assert.Equal(t, ts.CloseEndOfStream, u.Closed)
				assert.False(t, u.Damaged())
				assert.Less(t, len(u.Payload), 6000)
			},
		},
		{
			name:  "bounded stream cut at the end is not truncated",
			input: input[:(span(audioSpans, 7, 2).Packet)*ts.PacketSize],
			pid:   audioPID,
			check: func(t *testing.T, units []*ts.Unit) {
				u := units[7]
				assert.Equal(t, ts.CloseEndOfStream, u.Closed)
				assert.Less(t, len(u.Payload), u.DeclaredLength)
				assert.False(t, u.Truncated())
				assert.False(t, u.Damaged())
			},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			units, err := tstest.UnitsOf(tc.input, tc.pid)
			if tc.input != nil {
				assert.NoError(t, err)
			}
			tc.check(t, units)

			// Keeping damaged units leaves the stream as it is.
			if tc.input != nil && len(tc.input)%ts.PacketSize == 0 && tstest.PacketsOf(tc.input, ts.PIDPAT)[0] == 0 {
				output, err := transform(tc.input, ts.Config{Select: selectMedia()})
				assert.NoError(t, err)
				if !bytes.Contains([]byte(tc.name), []byte("cut")) {
					assert.True(t, bytes.Equal(tc.input, output))
				}
			}
		})
	}
}

func TestTransformer_OnLoss(t *testing.T) {
	t.Parallel()

	input := buildStream(streamOptions{frames: 12})
	video := tstest.PacketsOf(input, videoPID)
	audio := tstest.PacketsOf(input, audioPID)
	pcr := tstest.PacketsOf(input, pcrPID)
	pmt := tstest.PacketsOf(input, pmtPID)

	testcases := []struct {
		name  string
		input []byte
		want  []ts.Loss
	}{
		{name: "clean", input: input},
		{
			name:  "selected PID",
			input: tstest.Drop(input, video[20], video[21]),
			want:  []ts.Loss{{PID: videoPID, InputOffset: int64(video[22]-2) * ts.PacketSize, Packets: 2, Cause: ts.CauseContinuity}},
		},
		{
			name:  "PID that is not selected",
			input: tstest.Drop(input, audio[5]),
			want:  []ts.Loss{{PID: audioPID, InputOffset: int64(audio[6]-1) * ts.PacketSize, Packets: 1, Cause: ts.CauseContinuity}},
		},
		{
			name:  "adaptation only packets are not counted",
			input: tstest.Drop(input, pcr[2], pcr[3]),
		},
		{
			name:  "PSI PID",
			input: tstest.Drop(input, pmt[1]),
			want:  []ts.Loss{{PID: pmtPID, InputOffset: int64(pmt[2]-1) * ts.PacketSize, Packets: 1, Cause: ts.CauseContinuity}},
		},
		{
			name:  "transport error cannot be attributed",
			input: tstest.SetTEI(input, pcr[3]),
			want:  []ts.Loss{{PID: ts.PIDNull, InputOffset: int64(pcr[3]) * ts.PacketSize, Packets: 1, Cause: ts.CauseTransportError}},
		},
		{
			name:  "leading garbage",
			input: append([]byte{1, 2, 3}, input...),
			want:  []ts.Loss{{PID: ts.PIDNull, InputOffset: 3, Cause: ts.CauseSync}},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var got []ts.Loss
			_, err := transform(tc.input, ts.Config{
				Select: selectPID(videoPID, &tstest.KeepAll{}),
				OnLoss: func(loss ts.Loss) { got = append(got, loss) },
			})
			assert.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestTransformer_Replace(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name    string
		options streamOptions
		pid     uint16
		// payload returns the replacement payloads of unit number 3, given its original payload.
		payload func(original []byte) [][]byte
		// wantSize is -1, 0 or 1 for an output smaller than, equal to or larger than the input.
		wantGrowth bool
		raw        bool
	}{
		{
			name:    "smaller",
			options: streamOptions{frames: 8, interleave: true},
			pid:     videoPID,
			payload: func(original []byte) [][]byte { return [][]byte{original[:100]} },
		},
		{
			name:    "smaller with the original header bytes",
			options: streamOptions{frames: 8, interleave: true},
			pid:     videoPID,
			payload: func(original []byte) [][]byte { return [][]byte{original[:100]} },
			raw:     true,
		},
		{
			name:    "equal size but different content",
			options: streamOptions{frames: 8},
			pid:     videoPID,
			payload: func(original []byte) [][]byte { return [][]byte{pattern(77, len(original))} },
		},
		{
			name:       "larger",
			options:    streamOptions{frames: 8, interleave: true},
			pid:        videoPID,
			payload:    func(original []byte) [][]byte { return [][]byte{pattern(78, 3*len(original)+17)} },
			wantGrowth: true,
		},
		{
			name:    "removed",
			options: streamOptions{frames: 8},
			pid:     videoPID,
			payload: func(original []byte) [][]byte { return nil },
		},
		{
			name:    "empty payload",
			options: streamOptions{frames: 8},
			pid:     audioPID,
			payload: func(original []byte) [][]byte { return [][]byte{{}} },
		},
		{
			name:    "split into several PES packets",
			options: streamOptions{frames: 8},
			pid:     videoPID,
			payload: func(original []byte) [][]byte {
				return [][]byte{original[:1000], original[1000:1001], original[1001:]}
			},
		},
		{
			name:       "many small PES packets need more packets than the unit had",
			options:    streamOptions{frames: 8},
			pid:        audioPID,
			payload:    func(original []byte) [][]byte { return bytes.SplitAfter(original[:40], original[7:8]) },
			wantGrowth: false,
		},
		{
			name:    "smaller with PCR on the same PID",
			options: streamOptions{frames: 8, pcrOnVideo: true},
			pid:     videoPID,
			payload: func(original []byte) [][]byte { return [][]byte{original[:100]} },
		},
		{
			name:       "larger with PCR on the same PID",
			options:    streamOptions{frames: 8, pcrOnVideo: true, interleave: true},
			pid:        videoPID,
			payload:    func(original []byte) [][]byte { return [][]byte{pattern(79, 2*len(original))} },
			wantGrowth: true,
		},
		{
			name:       "larger bounded audio",
			options:    streamOptions{frames: 8, secondProgram: true},
			pid:        audioPID + 2,
			payload:    func(original []byte) [][]byte { return [][]byte{pattern(80, 5000)} },
			wantGrowth: true,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			input := buildStream(tc.options)
			before, err := tstest.PESOf(input, tc.pid)
			assert.NoError(t, err)
			payloads := tc.payload(before[3].Payload)

			seen := 0
			output, err := transform(input, ts.Config{Select: selectPID(tc.pid, ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error {
				seen++
				if seen != 4 {
					return e.Keep(u)
				}
				var pes []ts.PES
				for i, payload := range payloads {
					p := ts.PES{Header: u.Header, Payload: payload, RandomAccess: u.RandomAccess && i == 0}
					if tc.raw {
						p.RawHeader = u.RawHeader
					}
					p.Header.PTS = p.Header.PTS.Add(int64(i))
					pes = append(pes, p)
				}
				return e.Replace(u, pes...)
			}))})
			if !assert.NoError(t, err) {
				return
			}

			assert.Zero(t, len(output)%ts.PacketSize)
			if tc.wantGrowth {
				assert.Greater(t, len(output), len(input))
			} else if len(payloads) <= 1 {
				assert.Len(t, output, len(input))
			}
			assert.Empty(t, tstest.ContinuityErrors(output))
			assert.True(t, bytes.Equal(tstest.WithoutPID(input, tc.pid), tstest.WithoutPID(output, tc.pid)), "other PIDs changed")
			assert.Equal(t, pcrValues(input, tc.pid), pcrValues(output, tc.pid))
			for _, packet := range tstest.Split(output) {
				assert.True(t, ts.ParsePacket(packet).Valid)
			}

			after, err := tstest.PESOf(output, tc.pid)
			assert.NoError(t, err)
			var want []ts.PES
			want = append(want, before[:3]...)
			for i, payload := range payloads {
				p := before[3]
				p.Payload = payload
				p.RandomAccess = p.RandomAccess && i == 0
				want = append(want, p)
			}
			want = append(want, before[4:]...)
			if assert.Len(t, after, len(want)) {
				for i := range want {
					wantHeader := want[i].Header
					if i >= 3 && i < 3+len(payloads) {
						wantHeader.PTS = wantHeader.PTS.Add(int64(i - 3))
					}
					assert.Equal(t, wantHeader, after[i].Header, "PES %d", i)
					assert.True(t, bytes.Equal(want[i].Payload, after[i].Payload), "PES %d", i)
					assert.Equal(t, want[i].RandomAccess, after[i].RandomAccess, "PES %d", i)
				}
			}

			// The result is a clean stream: a second run changes nothing.
			again, err := transform(output, ts.Config{Select: selectMedia()})
			assert.NoError(t, err)
			assert.True(t, bytes.Equal(output, again))
		})
	}
}

func TestTransformer_ReplaceDamaged(t *testing.T) {
	t.Parallel()

	input := buildStream(streamOptions{frames: 8, videoSize: 6000, interleave: true, pcrOnVideo: true})
	spans := tstest.Spans(input, videoPID)
	packetOf := func(pes int, n int) int {
		for _, s := range spans {
			if s.PES == pes {
				if n == 0 {
					return s.Packet
				}
				n--
			}
		}
		panic("no such packet")
	}
	// conceal replaces every damaged unit by its surviving bytes.
	conceal := func(mark func(u *ts.Unit, e *ts.Emitter, p *ts.PES)) ts.Handler {
		return ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error {
			if !u.Damaged() {
				return e.Keep(u)
			}
			p := ts.PES{Header: u.Header, Payload: u.Payload}
			if mark != nil {
				mark(u, e, &p)
			}
			return e.Replace(u, p)
		})
	}

	testcases := []struct {
		name       string
		input      []byte
		handler    ts.Handler
		wantLosses int
	}{
		{
			name:    "loss inside a unit is healed",
			input:   tstest.Drop(input, packetOf(2, 4), packetOf(2, 5)),
			handler: conceal(nil),
		},
		{
			name:    "PCR packet lost",
			input:   tstest.Drop(input, packetOf(2, 3)),
			handler: conceal(nil),
		},
		{
			name:    "losses in neighbouring units",
			input:   tstest.Drop(input, packetOf(2, 4), packetOf(3, 7), packetOf(4, 30)),
			handler: conceal(nil),
		},
		{
			name:    "transport error packet is reused",
			input:   tstest.SetTEI(input, packetOf(2, 4)),
			handler: conceal(nil),
		},
		{
			name:    "scrambled packet is rewritten in the clear",
			input:   tstest.Scramble(input, packetOf(2, 4)),
			handler: conceal(nil),
		},
		{
			name:    "duplicate inside a replaced unit",
			input:   tstest.Duplicate(tstest.Drop(input, packetOf(2, 4)), packetOf(2, 8)-1),
			handler: conceal(nil),
		},
		{
			name:  "MarkLoss keeps one jump visible",
			input: tstest.Drop(input, packetOf(2, 4), packetOf(2, 5)),
			handler: conceal(func(u *ts.Unit, e *ts.Emitter, p *ts.PES) {
				e.MarkLoss()
			}),
			wantLosses: 1,
		},
		{
			name:  "Breaks keep the jump at its position",
			input: tstest.Drop(input, packetOf(2, 4), packetOf(2, 5)),
			handler: conceal(func(u *ts.Unit, e *ts.Emitter, p *ts.PES) {
				p.Breaks = []int{-1, 0, u.Gaps[0].Offset, u.Gaps[0].Offset, len(u.Payload), 1 << 30}
			}),
			wantLosses: 1,
		},
		{
			name:  "MarkLoss after Replace keeps a loss between units visible",
			input: tstest.Drop(input, packetOf(2, 32)),
			handler: ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error {
				if !u.Damaged() {
					return e.Keep(u)
				}
				err := e.Replace(u, ts.PES{Header: u.Header, Payload: u.Payload})
				e.MarkLoss()
				return err
			}),
			wantLosses: 1,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			damaged, err := tstest.UnitsOf(tc.input, videoPID)
			assert.NoError(t, err)

			output, err := transform(tc.input, ts.Config{Select: selectPID(videoPID, tc.handler)})
			if !assert.NoError(t, err) {
				return
			}
			losses := tstest.ContinuityErrors(output)
			assert.Len(t, losses, tc.wantLosses)
			assert.True(t, bytes.Equal(tstest.WithoutPID(tc.input, videoPID), tstest.WithoutPID(output, videoPID)), "other PIDs changed")
			for _, packet := range tstest.Split(output) {
				header := ts.ParsePacket(packet)
				assert.True(t, header.Valid)
				assert.False(t, header.TEI)
				assert.Zero(t, header.Scrambling)
			}

			// Every surviving PCR is still there, in order.
			var wantPCR []ts.PCR
			for _, packet := range tstest.Split(tc.input) {
				if header := ts.ParsePacket(packet); header.PID == videoPID && header.HasPCR && !header.TEI {
					wantPCR = append(wantPCR, header.PCR)
				}
			}
			assert.Equal(t, wantPCR, pcrValues(output, videoPID))

			repaired, err := tstest.UnitsOf(output, videoPID)
			assert.NoError(t, err)
			if assert.Len(t, repaired, len(damaged)) {
				for i := range damaged {
					assert.True(t, bytes.Equal(damaged[i].Payload, repaired[i].Payload), "unit %d", i)
					assert.Equal(t, damaged[i].Header.PTS, repaired[i].Header.PTS, "unit %d", i)
					if tc.wantLosses == 0 {
						assert.False(t, repaired[i].Damaged(), "unit %d", i)
					}
				}
			}
			if tc.name == "Breaks keep the jump at its position" {
				assert.Len(t, repaired[2].Gaps, 1)
				assert.Equal(t, damaged[2].Gaps[0].Offset, repaired[2].Gaps[0].Offset)
			}
		})
	}
}

func TestTransformer_Insert(t *testing.T) {
	t.Parallel()

	input := buildStream(streamOptions{frames: 8, interleave: true})
	spans := tstest.Spans(input, audioPID)
	var lost []int
	for _, s := range spans {
		if s.PES == 3 || s.PES == 4 {
			lost = append(lost, s.Packet)
		}
	}
	damaged := tstest.Drop(input, lost...)
	filler := func(i int) ts.PES {
		return ts.PES{Header: audioPES(i).Header, Payload: pattern(5000+i, 300)}
	}

	testcases := []struct {
		name    string
		input   []byte
		handler func() ts.Handler
		// want lists the expected payload source per unit: a non-negative
		// number is the original PES packet, a negative number -n-1 is filler n.
		want []int
	}{
		{
			name:  "InsertBefore fills the hole in front of the next unit",
			input: damaged,
			handler: func() ts.Handler {
				return ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error {
					if u.GapBefore() {
						if err := e.InsertBefore(u, filler(3), filler(4)); err != nil {
							return err
						}
					}
					return e.Keep(u)
				})
			},
			want: []int{0, 1, 2, -4, -5, 5, 6, 7},
		},
		{
			name:  "InsertBefore with lookahead",
			input: damaged,
			handler: func() ts.Handler {
				var held *ts.Unit
				return handler{
					unit: func(u *ts.Unit, e *ts.Emitter) error {
						if held != nil {
							if err := e.Keep(held); err != nil {
								return err
							}
						}
						held = u
						if u.GapBefore() {
							return e.InsertBefore(u, filler(3), filler(4))
						}
						return nil
					},
				}
			},
			want: []int{0, 1, 2, -4, -5, 5, 6, 7},
		},
		{
			name:  "InsertBefore followed by Replace",
			input: damaged,
			handler: func() ts.Handler {
				return ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error {
					if !u.GapBefore() {
						return e.Keep(u)
					}
					if err := e.InsertBefore(u, filler(3)); err != nil {
						return err
					}
					return e.Replace(u, filler(4), samePES(u))
				})
			},
			want: []int{0, 1, 2, -4, -5, 5, 6, 7},
		},
		{
			name:  "Append after the kept unit",
			input: damaged,
			handler: func() ts.Handler {
				return ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error {
					if err := e.Keep(u); err != nil {
						return err
					}
					if len(u.Gaps) > 0 {
						return e.Append(filler(3), filler(4))
					}
					return nil
				})
			},
			want: []int{0, 1, 2, -4, -5, 5, 6, 7},
		},
		{
			name:  "Append at the end of the stream",
			input: input,
			handler: func() ts.Handler {
				return handler{
					unit: func(u *ts.Unit, e *ts.Emitter) error { return e.Keep(u) },
					flush: func(e *ts.Emitter, reason ts.FlushReason) error {
						if reason != ts.FlushEndOfStream {
							return nil
						}
						return e.Append(filler(8))
					},
				}
			},
			want: []int{0, 1, 2, 3, 4, 5, 6, 7, -9},
		},
		{
			name:  "InsertBefore on an emitted unit appends",
			input: input,
			handler: func() ts.Handler {
				return ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error {
					if err := e.Keep(u); err != nil {
						return err
					}
					if u.Header.PTS == audioPES(7).Header.PTS {
						return e.InsertBefore(u, filler(8))
					}
					return nil
				})
			},
			want: []int{0, 1, 2, 3, 4, 5, 6, 7, -9},
		},
		{
			name:  "Insert without PES packets does nothing",
			input: input,
			handler: func() ts.Handler {
				return ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error {
					if err := e.InsertBefore(u); err != nil {
						return err
					}
					if err := e.Append(); err != nil {
						return err
					}
					return e.Keep(u)
				})
			},
			want: []int{0, 1, 2, 3, 4, 5, 6, 7},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			output, err := transform(tc.input, ts.Config{Select: selectPID(audioPID, tc.handler())})
			if !assert.NoError(t, err) {
				return
			}
			assert.Empty(t, tstest.ContinuityErrors(output))
			assert.True(t, bytes.Equal(tstest.WithoutPID(tc.input, audioPID), tstest.WithoutPID(output, audioPID)), "other PIDs changed")
			if len(tc.want) == 8 && tc.want[3] == 3 {
				assert.True(t, bytes.Equal(tc.input, output))
			}

			units, err := tstest.UnitsOf(output, audioPID)
			assert.NoError(t, err)
			if assert.Len(t, units, len(tc.want)) {
				for i, source := range tc.want {
					want := audioPES(source)
					if source < 0 {
						want = filler(-source - 1)
					}
					assert.Equal(t, want.Header, units[i].Header, "unit %d", i)
					assert.True(t, bytes.Equal(want.Payload, units[i].Payload), "unit %d", i)
					assert.False(t, units[i].Damaged(), "unit %d", i)
					assert.False(t, units[i].GapBefore(), "unit %d", i)
				}
			}

			// Inserted packets sit where the lost ones were: before the next
			// surviving PES packet of the PID.
			if tc.want[3] == -4 {
				position := func(data []byte, pts ts.Timestamp) int {
					for _, s := range tstest.Spans(data, audioPID) {
						header, _, _, err := ts.ParsePESHeader(data[s.Packet*ts.PacketSize+4:])
						if s.Header && err == nil && header.PTS == pts {
							return s.Packet
						}
					}
					return -1
				}
				after := position(output, audioPES(2).Header.PTS)
				inserted := position(output, audioPES(3).Header.PTS)
				next := position(output, audioPES(5).Header.PTS)
				assert.Less(t, after, inserted)
				assert.Less(t, inserted, next)
			}
		})
	}
}

func TestTransformer_EmitErrors(t *testing.T) {
	t.Parallel()

	errHandler := errors.New("handler failed")
	input := buildStream(streamOptions{frames: 8})
	big := ts.PES{Header: ts.PESHeader{StreamID: 0xC0, PTS: 0, DTS: ts.NoTimestamp}, Payload: make([]byte, 70000)}

	testcases := []struct {
		name    string
		handler func(other *ts.Unit) ts.Handler
		wantErr error
		// wantIdentity expects no error and an unchanged stream.
		wantIdentity bool
		// maxPending is the lookahead limit (0 for the default).
		maxPending int
	}{
		{
			name: "out of order",
			handler: func(other *ts.Unit) ts.Handler {
				var held *ts.Unit
				return ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error {
					if held == nil {
						held = u
						return nil
					}
					return e.Keep(u)
				})
			},
			wantErr: tsferrors.ErrInvalidEmit,
		},
		{
			name: "nil unit",
			handler: func(other *ts.Unit) ts.Handler {
				return ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error { return e.Replace(nil) })
			},
			wantErr: tsferrors.ErrInvalidEmit,
		},
		{
			name: "unit of another stream",
			handler: func(other *ts.Unit) ts.Handler {
				return ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error { return e.InsertBefore(other, big) })
			},
			wantErr: tsferrors.ErrInvalidEmit,
		},
		{
			name: "handler error",
			handler: func(other *ts.Unit) ts.Handler {
				return ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error { return errHandler })
			},
			wantErr: errHandler,
		},
		{
			name: "flush error",
			handler: func(other *ts.Unit) ts.Handler {
				return handler{flush: func(e *ts.Emitter, reason ts.FlushReason) error { return errHandler }}
			},
			wantErr: errHandler,
		},
		{
			name: "bounded PES packet too large to replace",
			handler: func(other *ts.Unit) ts.Handler {
				return ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error { return e.Replace(u, big) })
			},
			wantErr: tsferrors.ErrPESTooLarge,
		},
		{
			name: "bounded PES packet too large to insert",
			handler: func(other *ts.Unit) ts.Handler {
				return ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error { return e.InsertBefore(u, big) })
			},
			wantErr: tsferrors.ErrPESTooLarge,
		},
		{
			name: "failed replace leaves the unit untouched",
			handler: func(other *ts.Unit) ts.Handler {
				return ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error {
					if err := e.Replace(u, big); !errors.Is(err, tsferrors.ErrPESTooLarge) || u.Emitted() {
						return errHandler
					}
					return e.Keep(u)
				})
			},
			wantIdentity: true,
		},
		{
			name: "emitting twice is a no-op",
			handler: func(other *ts.Unit) ts.Handler {
				return ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error {
					if err := e.Keep(u); err != nil {
						return err
					}
					if !u.Emitted() {
						return errHandler
					}
					if err := e.Keep(u); err != nil {
						return err
					}
					return e.Replace(u, big)
				})
			},
			wantIdentity: true,
		},
		{
			name: "emitting after a flush is a no-op",
			handler: func(other *ts.Unit) ts.Handler {
				var held []*ts.Unit
				return handler{
					unit: func(u *ts.Unit, e *ts.Emitter) error {
						// Every unit but the newest was kept by a pressure flush.
						for _, h := range held {
							if !h.Emitted() {
								return errHandler
							}
							if err := e.Replace(h); err != nil {
								return err
							}
						}
						held = append(held, u)
						return nil
					},
				}
			},
			wantIdentity: true,
			maxPending:   1,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			video, err := tstest.UnitsOf(input, videoPID)
			assert.NoError(t, err)
			newConfig := func() ts.Config {
				return ts.Config{Select: selectPID(audioPID, tc.handler(video[0])), MaxPendingPackets: tc.maxPending}
			}
			output, err := transform(input, newConfig())
			if tc.wantIdentity {
				assert.NoError(t, err)
				assert.True(t, bytes.Equal(input, output))
				return
			}
			assert.ErrorIs(t, err, tc.wantErr)
			assert.ErrorIs(t, err, tsferrors.ErrInternalError)
			// Whatever was written before the error is a prefix of the input.
			assert.True(t, bytes.HasPrefix(input, output))

			// The error is sticky, also through WriteTo.
			transformer := ts.NewTransformer(bytes.NewReader(input), newConfig())
			_, err = io.Copy(io.Discard, transformer)
			assert.ErrorIs(t, err, tc.wantErr)
			n, err := transformer.Read(make([]byte, 10))
			assert.Zero(t, n)
			assert.ErrorIs(t, err, tc.wantErr)
		})
	}
}

func TestTransformer_InputErrors(t *testing.T) {
	t.Parallel()

	errSource := errors.New("source failed")
	input := buildStream(streamOptions{frames: 8})

	testcases := []struct {
		name       string
		reader     io.Reader
		wantErr    error
		wantOutput bool
	}{
		{name: "not a transport stream", reader: bytes.NewReader([]byte("tsfixer")), wantErr: tsferrors.ErrSyncNotFound},
		{name: "192 byte packets", reader: bytes.NewReader(withStride(input, 192, 4)), wantErr: tsferrors.ErrUnsupportedPacketSize},
		{name: "source fails at once", reader: iotest.ErrReader(errSource), wantErr: errSource},
		{
			name:       "source fails in the middle",
			reader:     io.MultiReader(bytes.NewReader(input[:len(input)/2]), iotest.ErrReader(errSource)),
			wantErr:    errSource,
			wantOutput: true,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			flushed := false
			transformer := ts.NewTransformer(tc.reader, ts.Config{Select: func(ts.Program, ts.Stream) ts.Handler {
				return handler{
					unit:  func(u *ts.Unit, e *ts.Emitter) error { return e.Keep(u) },
					flush: func(e *ts.Emitter, reason ts.FlushReason) error { flushed = true; return nil },
				}
			}})
			output, err := io.ReadAll(transformer)
			assert.ErrorIs(t, err, tc.wantErr)
			assert.True(t, bytes.HasPrefix(input, output))
			assert.Equal(t, tc.wantOutput, len(output) > 0)
			// A failing input is not the end of the stream: nothing is concealed for it.
			assert.False(t, flushed)

			n, err := transformer.Read(make([]byte, 10))
			assert.Zero(t, n)
			assert.ErrorIs(t, err, tc.wantErr)
		})
	}
}

func TestTransformer_Read(t *testing.T) {
	t.Parallel()

	input := buildStream(streamOptions{frames: 30})

	testcases := []struct {
		name string
		size int
	}{
		{name: "one byte", size: 1},
		{name: "less than a packet", size: 100},
		{name: "one packet", size: ts.PacketSize},
		{name: "odd size", size: 1000},
		{name: "large", size: 1 << 20},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			transformer := ts.NewTransformer(bytes.NewReader(input), ts.Config{Select: selectMedia()})
			n, err := transformer.Read(nil)
			assert.Zero(t, n)
			assert.NoError(t, err)

			var output []byte
			buffer := make([]byte, tc.size)
			calls := 0
			for {
				n, err := transformer.Read(buffer)
				output = append(output, buffer[:n]...)
				calls++
				if err != nil {
					assert.Equal(t, io.EOF, err)
					assert.Zero(t, n)
					break
				}
				if !assert.NotZero(t, n) {
					break
				}
			}
			assert.True(t, bytes.Equal(input, output))
			// Large reads are served in large batches, not packet by packet.
			if tc.size >= 1<<20 {
				assert.Less(t, calls, len(input)/(32<<10)+3)
			}
		})
	}
}

func TestTransformer_Pressure(t *testing.T) {
	t.Parallel()

	input := buildStream(streamOptions{frames: 20, interleave: true})
	// A stream whose audio stops while the video goes on.
	audio := tstest.PacketsOf(input, audioPID)
	stalled := tstest.Drop(input, audio[len(audio)/4:]...)

	testcases := []struct {
		name   string
		input  []byte
		config ts.Config
		// wantPressure expects at least one FlushPressure on the audio handler.
		wantPressure bool
		wantSplit    bool
	}{
		{name: "no pressure by default", input: input},
		{name: "lookahead limit", input: input, config: ts.Config{MaxPendingPackets: 60}, wantPressure: true},
		{name: "lookahead limit smaller than a unit", input: input, config: ts.Config{MaxPendingPackets: 2}, wantPressure: true, wantSplit: true},
		{name: "unit size limit", input: input, config: ts.Config{MaxUnitBytes: 250}, wantSplit: true},
		{name: "stalled stream without a limit holds everything", input: stalled},
		{name: "stalled stream", input: stalled, config: ts.Config{MaxIdlePackets: 50}, wantPressure: true, wantSplit: true},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var units []*ts.Unit
			var reasons []ts.FlushReason
			config := tc.config
			// The handler holds every unit back until it is flushed.
			config.Select = selectPID(audioPID, handler{
				unit: func(u *ts.Unit, e *ts.Emitter) error {
					units = append(units, u)
					return nil
				},
				flush: func(e *ts.Emitter, reason ts.FlushReason) error {
					reasons = append(reasons, reason)
					return nil
				},
			})
			output, err := transform(tc.input, config)
			assert.NoError(t, err)
			assert.True(t, bytes.Equal(tc.input, output))

			assert.Equal(t, tc.wantPressure, bytes.Contains(reasonBytes(reasons), []byte{byte(ts.FlushPressure)}))
			assert.Equal(t, ts.FlushEndOfStream, reasons[len(reasons)-1])

			var payload []byte
			split := false
			for i, u := range units {
				assert.True(t, u.Emitted())
				assert.False(t, u.Damaged(), "unit %d", i)
				// A continuation follows a split, except where the PES packet
				// ended exactly at the cut; a unit always has packets.
				if u.Continuation {
					assert.True(t, i > 0 && units[i-1].Closed == ts.CloseSplit, "unit %d", i)
				}
				assert.Positive(t, u.Packets(), "unit %d", i)
				split = split || u.Closed == ts.CloseSplit
				if u.Continuation {
					assert.Equal(t, units[i-1].Header, u.Header)
					assert.Nil(t, u.RawHeader)
					assert.Equal(t, -1, u.DeclaredLength)
				}
				payload = append(payload, u.Payload...)
			}
			assert.Equal(t, tc.wantSplit, split)
			want, err := tstest.ES(tc.input, audioPID)
			assert.NoError(t, err)
			assert.True(t, bytes.Equal(want, payload))
		})
	}
}

// reasonBytes converts flush reasons to bytes for searching.
func reasonBytes(reasons []ts.FlushReason) []byte {
	out := make([]byte, len(reasons))
	for i, reason := range reasons {
		out[i] = byte(reason)
	}
	return out
}

func TestTransformer_Reselect(t *testing.T) {
	t.Parallel()

	video := ts.Stream{PID: videoPID, Type: ts.StreamTypeMPEG2Video}
	audio := ts.Stream{PID: audioPID, Type: ts.StreamTypeAACADTS}
	second := ts.Stream{PID: audioPID + 1, Type: ts.StreamTypeAACADTS}
	asVideo := ts.Stream{PID: audioPID, Type: ts.StreamTypeMPEG2Video}
	program := func(version uint8, streams ...ts.Stream) ts.Program {
		return ts.Program{Number: 1, PMTPID: pmtPID, PCRPID: pcrPID, Version: version, Streams: streams}
	}

	type event struct {
		PID    uint16
		Type   uint8
		Units  int
		Closed ts.CloseReason
		Flush  []ts.FlushReason
	}

	testcases := []struct {
		name string
		// phases lists the PMT of each third of the stream.
		phases [3]ts.Program
		want   []event
	}{
		{
			name:   "unchanged streams keep their handler across versions",
			phases: [3]ts.Program{program(0, video, audio), program(1, video, audio), program(2, audio, video)},
			want: []event{
				{PID: videoPID, Type: ts.StreamTypeMPEG2Video, Units: 9, Closed: ts.CloseEndOfStream, Flush: []ts.FlushReason{ts.FlushEndOfStream}},
				{PID: audioPID, Type: ts.StreamTypeAACADTS, Units: 9, Closed: ts.CloseEndOfStream, Flush: []ts.FlushReason{ts.FlushEndOfStream}},
			},
		},
		{
			name:   "stream removed and added again",
			phases: [3]ts.Program{program(0, video, audio), program(1, video), program(2, video, audio)},
			want: []event{
				{PID: videoPID, Type: ts.StreamTypeMPEG2Video, Units: 9, Closed: ts.CloseEndOfStream, Flush: []ts.FlushReason{ts.FlushEndOfStream}},
				{PID: audioPID, Type: ts.StreamTypeAACADTS, Units: 3, Closed: ts.CloseReselect, Flush: []ts.FlushReason{ts.FlushReselect}},
				{PID: audioPID, Type: ts.StreamTypeAACADTS, Units: 3, Closed: ts.CloseEndOfStream, Flush: []ts.FlushReason{ts.FlushEndOfStream}},
			},
		},
		{
			name:   "stream_type changed",
			phases: [3]ts.Program{program(0, audio), program(1, asVideo), program(1, asVideo)},
			want: []event{
				{PID: audioPID, Type: ts.StreamTypeAACADTS, Units: 3, Closed: ts.CloseReselect, Flush: []ts.FlushReason{ts.FlushReselect}},
				{PID: audioPID, Type: ts.StreamTypeMPEG2Video, Units: 6, Closed: ts.CloseEndOfStream, Flush: []ts.FlushReason{ts.FlushEndOfStream}},
			},
		},
		{
			name:   "stream appears later",
			phases: [3]ts.Program{program(0, video), program(1, video, second), program(1, video, second)},
			want: []event{
				{PID: videoPID, Type: ts.StreamTypeMPEG2Video, Units: 9, Closed: ts.CloseEndOfStream, Flush: []ts.FlushReason{ts.FlushEndOfStream}},
				{PID: audioPID + 1, Type: ts.StreamTypeAACADTS, Units: 6, Closed: ts.CloseEndOfStream, Flush: []ts.FlushReason{ts.FlushEndOfStream}},
			},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			b := tstest.NewBuilder()
			for i := range 9 {
				if i%3 == 0 {
					b.AddProgram(tc.phases[i/3]).PSI()
				}
				b.PCR(pcrPID, ts.PCR(27000000+900900*i))
				b.PES(videoPID, videoPES(i, 1000))
				b.PES(audioPID, audioPES(i))
				b.PES(audioPID+1, audioPES(100+i))
				b.PSI()
			}
			input := b.Bytes()

			var handlers []*tstest.KeepAll
			var got []event
			output, err := transform(input, ts.Config{Select: func(program ts.Program, stream ts.Stream) ts.Handler {
				assert.Equal(t, uint16(1), program.Number)
				assert.Equal(t, pmtPID, program.PMTPID)
				h := &tstest.KeepAll{}
				handlers = append(handlers, h)
				got = append(got, event{PID: stream.PID, Type: stream.Type})
				return h
			}})
			assert.NoError(t, err)
			assert.True(t, bytes.Equal(input, output))
			for i, h := range handlers {
				got[i].Units = len(h.Units)
				got[i].Flush = h.Flushes
				if len(h.Units) > 0 {
					got[i].Closed = h.Units[len(h.Units)-1].Closed
				}
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestTransformer_SharedPID(t *testing.T) {
	t.Parallel()

	// Two programs list the same audio PID; it is offered once, with the
	// first program in PAT order.
	b := tstest.NewBuilder()
	b.AddProgram(ts.Program{Number: 7, PMTPID: pmtPID + 1, PCRPID: pcrPID, Streams: []ts.Stream{{PID: audioPID, Type: ts.StreamTypeAACADTS}}})
	b.AddProgram(ts.Program{Number: 3, PMTPID: pmtPID, PCRPID: pcrPID, Streams: []ts.Stream{{PID: audioPID, Type: ts.StreamTypeAACADTS}, {PID: videoPID, Type: ts.StreamTypeMPEG2Video}}})
	for i := range 4 {
		b.PSI()
		b.PES(audioPID, audioPES(i))
		b.PES(videoPID, videoPES(i, 500))
	}
	input := b.Bytes()

	var got [][2]uint16
	output, err := transform(input, ts.Config{Select: func(program ts.Program, stream ts.Stream) ts.Handler {
		got = append(got, [2]uint16{program.Number, stream.PID})
		return &tstest.KeepAll{}
	}})
	assert.NoError(t, err)
	assert.True(t, bytes.Equal(input, output))
	assert.ElementsMatch(t, [][2]uint16{{7, audioPID}, {3, videoPID}}, got)
}

func TestTransformer_PCRDiscontinuity(t *testing.T) {
	t.Parallel()

	b := tstest.NewBuilder().AddProgram(ts.Program{Number: 1, PMTPID: pmtPID, PCRPID: pcrPID, Streams: []ts.Stream{{PID: videoPID, Type: ts.StreamTypeMPEG2Video}}})
	b.PSI()
	for i := range 6 {
		b.PCR(pcrPID, ts.PCR(27000000+900900*i))
		if i == 3 {
			// Flag the PCR packet in front of PES packet 3.
			data := b.Bytes()
			packet := data[len(data)-ts.PacketSize:]
			packet[5] |= 0x80
			b = tstest.NewBuilder().AddProgram(ts.Program{Number: 1, PMTPID: pmtPID, PCRPID: pcrPID, Streams: []ts.Stream{{PID: videoPID, Type: ts.StreamTypeMPEG2Video}}})
			for _, p := range tstest.Split(data) {
				b.Raw(p)
			}
			b.SetCC(videoPID, 3)
		}
		b.PES(videoPID, videoPES(i, 100))
	}
	units, err := tstest.UnitsOf(b.Bytes(), videoPID)
	assert.NoError(t, err)
	if assert.Len(t, units, 6) {
		for i, u := range units {
			assert.Equal(t, i == 3, u.PCRDiscontinuity, "unit %d", i)
			assert.False(t, u.Discontinuity, "unit %d", i)
			assert.Equal(t, ts.PCR(27000000+900900*i), u.PCR, "unit %d", i)
			assert.Equal(t, u.InputOffset-ts.PacketSize, u.PCRInputOffset, "unit %d", i)
		}
	}
}

// TestTransformer_Memory checks that a long stream is processed with bounded
// memory. It is not parallel because it measures the heap of the process.
func TestTransformer_Memory(t *testing.T) {
	chunk := buildStream(streamOptions{frames: 64, videoSize: 60000, interleave: true})
	repeat := (64<<20)/len(chunk) + 1
	held := []*ts.Unit{}

	transformer := ts.NewTransformer(tstest.Reader(chunk, repeat), ts.Config{Select: func(program ts.Program, stream ts.Stream) ts.Handler {
		// A handler with a lookahead of a few units, like a real fixer.
		return handler{
			unit: func(u *ts.Unit, e *ts.Emitter) error {
				held = append(held, u)
				if len(held) < 8 {
					return nil
				}
				for _, h := range held {
					if h.Stream.PID == u.Stream.PID {
						if err := e.Keep(h); err != nil {
							return err
						}
					}
				}
				kept := held[:0]
				for _, h := range held {
					if !h.Emitted() {
						kept = append(kept, h)
					}
				}
				held = kept
				return nil
			},
		}
	}})

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	peak := uint64(0)
	total := int64(0)
	buffer := make([]byte, 1<<20)
	for {
		n, err := transformer.Read(buffer)
		total += int64(n)
		if total%(8<<20) < int64(n) {
			runtime.ReadMemStats(&after)
			peak = max(peak, after.HeapAlloc)
		}
		if err != nil {
			assert.Equal(t, io.EOF, err)
			break
		}
	}
	assert.Equal(t, int64(len(chunk))*int64(repeat), total)
	assert.Less(t, peak, before.HeapAlloc+(24<<20), "heap grew with the stream")
}

// TestTransformer_Abandoned checks that a Transformer that is not read to the
// end leaves nothing running. It is not parallel because it counts goroutines.
func TestTransformer_Abandoned(t *testing.T) {
	before := runtime.NumGoroutine()
	input := buildStream(streamOptions{frames: 40})
	for range 20 {
		transformer := ts.NewTransformer(bytes.NewReader(input), ts.Config{Select: selectMedia()})
		_, err := transformer.Read(make([]byte, 1000))
		assert.NoError(t, err)
	}
	// The goroutine of the test before this one may still have been about to
	// exit when they were counted first, so there may be fewer now.
	assert.LessOrEqual(t, runtime.NumGoroutine(), before)
}

func BenchmarkTransformerKeep(b *testing.B) {
	chunk := buildStream(streamOptions{frames: 64, videoSize: 60000, interleave: true})
	repeat := (32<<20)/len(chunk) + 1
	b.SetBytes(int64(len(chunk)) * int64(repeat))
	b.ReportAllocs()
	for b.Loop() {
		transformer := ts.NewTransformer(tstest.Reader(chunk, repeat), ts.Config{Select: func(program ts.Program, stream ts.Stream) ts.Handler {
			return ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) error { return e.Keep(u) })
		}})
		if _, err := io.Copy(io.Discard, transformer); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTransformerPassThrough(b *testing.B) {
	chunk := buildStream(streamOptions{frames: 64, videoSize: 60000, interleave: true})
	repeat := (32<<20)/len(chunk) + 1
	b.SetBytes(int64(len(chunk)) * int64(repeat))
	b.ReportAllocs()
	for b.Loop() {
		transformer := ts.NewTransformer(tstest.Reader(chunk, repeat), ts.Config{})
		if _, err := io.Copy(io.Discard, transformer); err != nil {
			b.Fatal(err)
		}
	}
}
