package video_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
)

func TestBitWriter(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name   string
		prefix []byte
		fields []video.BitField
		want   []byte
	}{
		{
			name: "nothing",
			want: nil,
		},
		{
			name:   "single bit is padded with zeros",
			fields: []video.BitField{bit(1, 1)},
			want:   []byte{0x80},
		},
		{
			name:   "whole byte",
			fields: []video.BitField{bit(0xA5, 8)},
			want:   []byte{0xA5},
		},
		{
			name:   "fields cross byte boundaries",
			fields: []video.BitField{bit(0x5, 3), bit(0x1FF, 9), bit(0x0, 2), bit(0x3, 2)},
			want:   []byte{0xBF, 0xF3},
		},
		{
			name:   "value is masked to its size",
			fields: []video.BitField{bit(0xFFFFFFFF, 4), bit(0, 4)},
			want:   []byte{0xF0},
		},
		{
			name:   "32 bit field behind 7 bits",
			fields: []video.BitField{bit(0, 7), bit(0x80000001, 32), bit(1, 1)},
			want:   []byte{0x01, 0x00, 0x00, 0x00, 0x03},
		},
		{
			name:   "appends to the destination",
			prefix: []byte{0x00, 0x00, 0x01},
			fields: []video.BitField{bit(0xB5, 8), bit(0x8, 4)},
			want:   []byte{0x00, 0x00, 0x01, 0xB5, 0x80},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := video.WriteBits(tc.prefix, tc.fields...)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestBitReader(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name         string
		data         []byte
		sizes        []uint
		want         []uint32
		wantConsumed int
		wantOverrun  bool
	}{
		{
			name:         "nothing read",
			data:         []byte{0xFF},
			wantConsumed: 0,
		},
		{
			name:         "fields cross byte boundaries",
			data:         []byte{0xBF, 0xF3},
			sizes:        []uint{3, 9, 2, 2},
			want:         []uint32{0x5, 0x1FF, 0x0, 0x3},
			wantConsumed: 2,
		},
		{
			name:         "partly read byte counts as consumed",
			data:         []byte{0x80, 0x40},
			sizes:        []uint{1, 8},
			want:         []uint32{1, 0},
			wantConsumed: 2,
		},
		{
			name:         "32 bits",
			data:         []byte{0x12, 0x34, 0x56, 0x78},
			sizes:        []uint{32},
			want:         []uint32{0x12345678},
			wantConsumed: 4,
		},
		{
			name:         "reading past the end yields zeros and overrun",
			data:         []byte{0xFF},
			sizes:        []uint{4, 8},
			want:         []uint32{0xF, 0xF0},
			wantConsumed: 2,
			wantOverrun:  true,
		},
		{
			name:         "empty input",
			sizes:        []uint{1},
			want:         []uint32{0},
			wantConsumed: 1,
			wantOverrun:  true,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, consumed, overrun := video.ReadBits(tc.data, tc.sizes...)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.wantConsumed, consumed)
			assert.Equal(t, tc.wantOverrun, overrun)
		})
	}
}
