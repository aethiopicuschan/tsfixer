package ts_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

func TestCRC32(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name  string
		input []byte
		want  uint32
	}{
		{name: "empty", input: nil, want: 0xFFFFFFFF},
		{name: "check value of CRC-32/MPEG-2", input: []byte("123456789"), want: 0x0376E6E7},
		{
			name: "PAT with its CRC yields zero",
			input: []byte{
				0x00, 0xB0, 0x0D, 0x00, 0x01, 0xC1, 0x00, 0x00,
				0x00, 0x01, 0xF0, 0x00, 0x2A, 0xB1, 0x04, 0xB2,
			},
			want: 0,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, ts.CRC32(tc.input))
		})
	}
}
