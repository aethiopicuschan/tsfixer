package fixer_test

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

const (
	combinePMTPID   uint16 = 0x1F0
	combineVideoPID uint16 = 0x100
	combineAudioPID uint16 = 0x110
)

// errBroken is the error of a fixer that fails.
var errBroken = errors.New("broken")

// marker is a fixer that replaces the payload of every PES packet of the
// streams of one type by its mark.
type marker struct {
	streamType uint8
	mark       byte
}

// Type implements types.Fixer.
func (m marker) Type() (t types.Type) {
	t = types.TypeVideo
	return
}

// Name implements types.Fixer.
func (m marker) Name() (name string) {
	name = "marker"
	return
}

// Description implements types.Fixer.
func (m marker) Description() (description string) {
	description = "marker for tests"
	return
}

// Fix implements types.Fixer.
func (m marker) Fix(input io.Reader) (output io.Reader, err error) {
	output = ts.NewTransformer(input, ts.Config{Select: m.Select})
	return
}

// Select implements types.StreamFixer.
func (m marker) Select(program ts.Program, stream ts.Stream) (handler ts.Handler) {
	if stream.Type != m.streamType {
		return
	}
	handler = ts.HandlerFunc(func(u *ts.Unit, e *ts.Emitter) (err error) {
		err = e.Replace(u, ts.PES{RawHeader: u.RawHeader, Payload: bytes.Repeat([]byte{m.mark}, len(u.Payload))})
		return
	})
	return
}

// plain is a fixer without a handler of its own: it appends its mark to
// the stream as a whole, or fails.
type plain struct {
	mark byte
	fail bool
}

// Type implements types.Fixer.
func (p plain) Type() (t types.Type) {
	t = types.TypeAudio
	return
}

// Name implements types.Fixer.
func (p plain) Name() (name string) {
	name = "plain"
	return
}

// Description implements types.Fixer.
func (p plain) Description() (description string) {
	description = "plain for tests"
	return
}

// Fix implements types.Fixer.
func (p plain) Fix(input io.Reader) (output io.Reader, err error) {
	if p.fail {
		err = errBroken
		return
	}
	null := make([]byte, ts.PacketSize)
	null[0], null[1], null[2], null[3] = 0x47, 0x1F, 0xFF, 0x10
	null[4] = p.mark
	output = io.MultiReader(input, bytes.NewReader(null))
	return
}

// combineStream returns a stream with three PES packets on a video and on
// an audio PID.
func combineStream() (data []byte) {
	b := tstest.NewBuilder()
	b.AddProgram(ts.Program{
		Number: 1,
		PMTPID: combinePMTPID,
		PCRPID: ts.PIDNull,
		Streams: []ts.Stream{
			{PID: combineVideoPID, Type: ts.StreamTypeMPEG2Video},
			{PID: combineAudioPID, Type: ts.StreamTypeAACADTS},
		},
	})
	b.PSI()
	for i := range 3 {
		pts := ts.Timestamp(90000 + 3003*i)
		b.PES(combineVideoPID, ts.PES{Header: ts.PESHeader{StreamID: 0xE0, PTS: pts, DTS: ts.NoTimestamp, Unbounded: true}, Payload: bytes.Repeat([]byte{1}, 400)})
		b.PES(combineAudioPID, ts.PES{Header: ts.PESHeader{StreamID: 0xC0, PTS: pts, DTS: ts.NoTimestamp}, Payload: bytes.Repeat([]byte{2}, 300)})
	}
	data = b.Bytes()
	return
}

func TestFix(t *testing.T) {
	t.Parallel()

	video := marker{streamType: ts.StreamTypeMPEG2Video, mark: 0xAA}
	audio := marker{streamType: ts.StreamTypeAACADTS, mark: 0xBB}
	other := marker{streamType: ts.StreamTypeMPEG2Video, mark: 0xCC}

	testcases := []struct {
		name   string
		fixers []types.Fixer
		// wantVideo and wantAudio are the bytes the payloads have to
		// consist of.
		wantVideo byte
		wantAudio byte
		// wantTail lists the marks of the packets appended to the stream.
		wantTail []byte
		wantErr  error
	}{
		{
			name:      "no fixers",
			wantVideo: 1,
			wantAudio: 2,
		},
		{
			name:      "one stream fixer",
			fixers:    []types.Fixer{video},
			wantVideo: 0xAA,
			wantAudio: 2,
		},
		{
			name:      "two stream fixers share a pass",
			fixers:    []types.Fixer{video, audio},
			wantVideo: 0xAA,
			wantAudio: 0xBB,
		},
		{
			name:      "the first fixer that selects a stream gets it",
			fixers:    []types.Fixer{audio, other, video},
			wantVideo: 0xCC,
			wantAudio: 0xBB,
		},
		{
			name:      "other fixers are chained",
			fixers:    []types.Fixer{plain{mark: 7}, video, plain{mark: 8}, audio},
			wantVideo: 0xAA,
			wantAudio: 0xBB,
			wantTail:  []byte{7, 8},
		},
		{
			name:      "other fixers only",
			fixers:    []types.Fixer{plain{mark: 7}},
			wantVideo: 1,
			wantAudio: 2,
			wantTail:  []byte{7},
		},
		{
			name:    "failing fixer",
			fixers:  []types.Fixer{video, plain{fail: true}, audio},
			wantErr: errBroken,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			input := combineStream()
			output, err := fixer.Fix(bytes.NewReader(input), tc.fixers...)
			if tc.wantErr != nil {
				assert.ErrorIs(t, err, tc.wantErr)
				assert.Nil(t, output)
				return
			}
			if !assert.NoError(t, err) || !assert.NotNil(t, output) {
				return
			}
			out, err := io.ReadAll(output)
			assert.NoError(t, err)
			for pid, want := range map[uint16]byte{combineVideoPID: tc.wantVideo, combineAudioPID: tc.wantAudio} {
				units, err := tstest.UnitsOf(out, pid)
				assert.NoError(t, err)
				if !assert.Len(t, units, 3) {
					continue
				}
				for _, u := range units {
					assert.Equal(t, bytes.Repeat([]byte{want}, len(u.Payload)), u.Payload)
				}
			}
			var tail []byte
			for _, index := range tstest.PacketsOf(out, ts.PIDNull) {
				tail = append(tail, out[index*ts.PacketSize+4])
			}
			assert.Equal(t, tc.wantTail, tail)
			assert.Empty(t, tstest.ContinuityErrors(out))
		})
	}
}
