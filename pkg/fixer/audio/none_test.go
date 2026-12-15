package audio_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/audio"
)

func TestNone_Fix(t *testing.T) {
	t.Parallel()

	// A single 188-byte TS packet: sync byte followed by a counting payload.
	packet := make([]byte, 188)
	packet[0] = 0x47
	for i := 1; i < len(packet); i++ {
		packet[i] = byte(i)
	}

	testcases := []struct {
		name  string
		input []byte
	}{
		{
			name:  "empty",
			input: []byte{},
		},
		{
			name:  "single byte",
			input: []byte{0x47},
		},
		{
			name:  "text",
			input: []byte("tsfixer"),
		},
		{
			name:  "zero bytes",
			input: make([]byte, 1024),
		},
		{
			name:  "single TS packet",
			input: packet,
		},
		{
			name:  "multiple TS packets",
			input: bytes.Repeat(packet, 1000),
		},
		{
			name:  "truncated TS packet",
			input: packet[:100],
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			output, err := audio.NewNone().Fix(bytes.NewReader(tc.input))
			assert.NoError(t, err)
			if !assert.NotNil(t, output) {
				return
			}

			got, err := io.ReadAll(output)
			assert.NoError(t, err)
			assert.Equal(t, tc.input, got)
		})
	}
}
