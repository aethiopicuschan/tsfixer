package ts_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

// rawPacket builds a packet from its first bytes; the rest is filled with 0xFF.
func rawPacket(head ...byte) []byte {
	packet := make([]byte, ts.PacketSize)
	for i := range packet {
		packet[i] = 0xFF
	}
	copy(packet, head)
	return packet
}

func TestParsePacket(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name   string
		packet []byte
		want   ts.Packet
	}{
		{
			name:   "payload only",
			packet: rawPacket(0x47, 0x41, 0x00, 0x17),
			want:   ts.Packet{PUSI: true, PID: 0x100, HasPayload: true, CC: 7, PayloadOffset: 4, Valid: true},
		},
		{
			name:   "priority and scrambling",
			packet: rawPacket(0x47, 0x3F, 0xFE, 0x91),
			want:   ts.Packet{Priority: true, PID: 0x1FFE, Scrambling: 2, HasPayload: true, CC: 1, PayloadOffset: 4, Valid: true},
		},
		{
			name:   "transport error",
			packet: rawPacket(0x47, 0x81, 0x00, 0x10),
			want:   ts.Packet{TEI: true, PID: 0x100, HasPayload: true, PayloadOffset: 4, Valid: true},
		},
		{
			name:   "adaptation with PCR and payload",
			packet: rawPacket(0x47, 0x01, 0x00, 0x30, 0x07, 0x50, 0x00, 0x00, 0x00, 0x01, 0x7E, 0x05),
			want: ts.Packet{
				PID: 0x100, HasAdaptation: true, HasPayload: true, RandomAccess: true,
				HasPCR: true, PCR: 2*300 + 5, PayloadOffset: 12, Valid: true,
			},
		},
		{
			name:   "adaptation of length zero",
			packet: rawPacket(0x47, 0x01, 0x00, 0x30, 0x00),
			want:   ts.Packet{PID: 0x100, HasAdaptation: true, HasPayload: true, PayloadOffset: 5, Valid: true},
		},
		{
			name:   "adaptation only with discontinuity",
			packet: rawPacket(0x47, 0x01, 0x00, 0x2A, 183, 0x80),
			want:   ts.Packet{PID: 0x100, HasAdaptation: true, CC: 10, Discontinuity: true, PayloadOffset: ts.PacketSize, Valid: true},
		},
		{
			name:   "largest adaptation with payload",
			packet: rawPacket(0x47, 0x01, 0x00, 0x30, 182, 0x00),
			want:   ts.Packet{PID: 0x100, HasAdaptation: true, HasPayload: true, PayloadOffset: 187, Valid: true},
		},
		{
			name:   "null packet is always valid",
			packet: rawPacket(0x47, 0x1F, 0xFF, 0x00),
			want:   ts.Packet{PID: ts.PIDNull, HasPayload: true, PayloadOffset: 4, Valid: true},
		},
		{
			name:   "wrong sync byte",
			packet: rawPacket(0x48, 0x01, 0x00, 0x10),
			want:   ts.Packet{PayloadOffset: ts.PacketSize},
		},
		{
			name:   "short buffer",
			packet: []byte{0x47, 0x01, 0x00, 0x10},
			want:   ts.Packet{PayloadOffset: ts.PacketSize},
		},
		{
			name:   "adaptation_field_control 00",
			packet: rawPacket(0x47, 0x01, 0x00, 0x05),
			want:   ts.Packet{PID: 0x100, CC: 5, PayloadOffset: ts.PacketSize},
		},
		{
			name:   "adaptation too long for payload",
			packet: rawPacket(0x47, 0x01, 0x00, 0x30, 183, 0x00),
			want:   ts.Packet{PID: 0x100, HasAdaptation: true, HasPayload: true, PayloadOffset: ts.PacketSize},
		},
		{
			name:   "adaptation only with wrong length",
			packet: rawPacket(0x47, 0x01, 0x00, 0x20, 100, 0x00),
			want:   ts.Packet{PID: 0x100, HasAdaptation: true, PayloadOffset: ts.PacketSize},
		},
		{
			name:   "PCR overflowing the adaptation field",
			packet: rawPacket(0x47, 0x01, 0x00, 0x30, 0x03, 0x10),
			want:   ts.Packet{PID: 0x100, HasAdaptation: true, HasPayload: true, PayloadOffset: ts.PacketSize},
		},
		{
			name:   "private data overflowing the adaptation field",
			packet: rawPacket(0x47, 0x01, 0x00, 0x30, 0x04, 0x02, 0x09),
			want:   ts.Packet{PID: 0x100, HasAdaptation: true, HasPayload: true, PayloadOffset: ts.PacketSize},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, ts.ParsePacket(tc.packet))
		})
	}
}

func TestNullPacket(t *testing.T) {
	t.Parallel()

	packet := ts.NullPacket()
	assert.Len(t, packet, ts.PacketSize)
	assert.Equal(t, []byte{0x47, 0x1F, 0xFF, 0x10}, packet[:4])
	header := ts.ParsePacket(packet)
	assert.True(t, header.Valid)
	assert.Equal(t, ts.PIDNull, header.PID)
	for _, b := range packet[4:] {
		assert.Equal(t, byte(0xFF), b)
	}
}
