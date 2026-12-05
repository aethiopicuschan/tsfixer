package ts_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

func TestPESHeader_RoundTrip(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name           string
		header         ts.PESHeader
		payloadLen     int
		wantHeaderLen  int
		wantPayloadLen int
	}{
		{
			name:           "no time stamps",
			header:         ts.PESHeader{StreamID: 0xC0, PTS: ts.NoTimestamp, DTS: ts.NoTimestamp},
			payloadLen:     100,
			wantHeaderLen:  9,
			wantPayloadLen: 100,
		},
		{
			name:           "PTS only",
			header:         ts.PESHeader{StreamID: 0xC0, PTS: 0x1_2345_6789, DTS: ts.NoTimestamp, DataAlignment: true},
			payloadLen:     600,
			wantHeaderLen:  14,
			wantPayloadLen: 600,
		},
		{
			name:           "PTS and DTS on unbounded video",
			header:         ts.PESHeader{StreamID: 0xE0, PTS: 9009, DTS: 3003, Unbounded: true, Priority: true, Copyright: true, Original: true},
			payloadLen:     100000,
			wantHeaderLen:  19,
			wantPayloadLen: -1,
		},
		{
			name:           "largest time stamp",
			header:         ts.PESHeader{StreamID: 0xE0, PTS: 1<<33 - 1, DTS: 1<<33 - 2, Unbounded: true},
			payloadLen:     10,
			wantHeaderLen:  19,
			wantPayloadLen: -1,
		},
		{
			name:           "private_stream_2 has no optional header",
			header:         ts.PESHeader{StreamID: 0xBF, PTS: ts.NoTimestamp, DTS: ts.NoTimestamp},
			payloadLen:     300,
			wantHeaderLen:  6,
			wantPayloadLen: 300,
		},
		{
			name:           "empty bounded payload",
			header:         ts.PESHeader{StreamID: 0xBD, PTS: 1, DTS: ts.NoTimestamp},
			payloadLen:     0,
			wantHeaderLen:  14,
			wantPayloadLen: 0,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			raw, err := ts.AppendPESHeader([]byte{0xAA}, tc.header, tc.payloadLen)
			if !assert.NoError(t, err) {
				return
			}
			assert.Equal(t, byte(0xAA), raw[0])
			header, headerLen, payloadLen, err := ts.ParsePESHeader(raw[1:])
			assert.NoError(t, err)
			assert.Equal(t, tc.header, header)
			assert.Equal(t, tc.wantHeaderLen, headerLen)
			assert.Equal(t, tc.wantHeaderLen, len(raw)-1)
			assert.Equal(t, tc.wantPayloadLen, payloadLen)
		})
	}
}

func TestAppendPESHeader_Size(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name          string
		header        ts.PESHeader
		payloadLen    int
		wantUnbounded bool
		wantErr       error
	}{
		{
			name:       "audio at the limit",
			header:     ts.PESHeader{StreamID: 0xC0, PTS: 0, DTS: ts.NoTimestamp},
			payloadLen: 65535 - 8,
		},
		{
			name:       "audio over the limit",
			header:     ts.PESHeader{StreamID: 0xC0, PTS: 0, DTS: ts.NoTimestamp},
			payloadLen: 65535 - 7,
			wantErr:    tsferrors.ErrPESTooLarge,
		},
		{
			name:          "bounded video over the limit becomes unbounded",
			header:        ts.PESHeader{StreamID: 0xE0, PTS: 0, DTS: ts.NoTimestamp},
			payloadLen:    70000,
			wantUnbounded: true,
		},
		{
			name:       "private_stream_2 over the limit",
			header:     ts.PESHeader{StreamID: 0xBF},
			payloadLen: 65536,
			wantErr:    tsferrors.ErrPESTooLarge,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			raw, err := ts.AppendPESHeader(nil, tc.header, tc.payloadLen)
			if tc.wantErr != nil {
				assert.ErrorIs(t, err, tc.wantErr)
				return
			}
			if !assert.NoError(t, err) {
				return
			}
			header, _, _, err := ts.ParsePESHeader(raw)
			assert.NoError(t, err)
			assert.Equal(t, tc.wantUnbounded, header.Unbounded)
		})
	}
}

func TestAppendPESHeader_EqualDTSIsOmitted(t *testing.T) {
	t.Parallel()

	raw, err := ts.AppendPESHeader(nil, ts.PESHeader{StreamID: 0xE0, PTS: 3003, DTS: 3003, Unbounded: true}, 1)
	assert.NoError(t, err)
	header, headerLen, _, err := ts.ParsePESHeader(raw)
	assert.NoError(t, err)
	assert.Equal(t, 14, headerLen)
	assert.Equal(t, ts.NoTimestamp, header.DTS)
	assert.Equal(t, ts.Timestamp(3003), header.DecodeTime())
}

func TestParsePESHeader_Invalid(t *testing.T) {
	t.Parallel()

	valid, err := ts.AppendPESHeader(nil, ts.PESHeader{StreamID: 0xE0, PTS: 9009, DTS: 3003, Unbounded: true}, 0)
	assert.NoError(t, err)
	mutate := func(index int, value byte) []byte {
		b := append([]byte{}, valid...)
		b[index] = value
		return b
	}

	testcases := []struct {
		name  string
		input []byte
	}{
		{name: "empty", input: nil},
		{name: "shorter than the fixed part", input: valid[:5]},
		{name: "shorter than the flags", input: valid[:8]},
		{name: "shorter than PES_header_data_length", input: valid[:18]},
		{name: "wrong start code", input: mutate(2, 0x02)},
		{name: "wrong marker bits", input: mutate(6, 0x00)},
		{name: "forbidden PTS_DTS_flags", input: mutate(7, 0x40)},
		{name: "wrong PTS prefix", input: mutate(9, valid[9]&0x0F|0x20)},
		{name: "PTS marker bit cleared", input: mutate(13, valid[13]&0xFE)},
		{name: "DTS marker bit cleared", input: mutate(16, valid[16]&0xFE)},
		{name: "PES_header_data_length too small for PTS and DTS", input: mutate(8, 5)},
		{name: "PES_packet_length smaller than the header", input: mutate(5, 4)},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, _, _, err := ts.ParsePESHeader(tc.input)
			assert.ErrorIs(t, err, tsferrors.ErrInvalidPES)
		})
	}
}

func TestHasOptionalHeader(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name     string
		streamID uint8
		want     bool
	}{
		{name: "video", streamID: 0xE0, want: true},
		{name: "audio", streamID: 0xC0, want: true},
		{name: "private_stream_1", streamID: 0xBD, want: true},
		{name: "private_stream_2", streamID: 0xBF, want: false},
		{name: "padding_stream", streamID: 0xBE, want: false},
		{name: "program_stream_map", streamID: 0xBC, want: false},
		{name: "ECM", streamID: 0xF0, want: false},
		{name: "DSMCC", streamID: 0xF2, want: false},
		{name: "program_stream_directory", streamID: 0xFF, want: false},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, ts.HasOptionalHeader(tc.streamID))
		})
	}
}

func TestPESHeader_DecodeTime(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name   string
		header ts.PESHeader
		want   ts.Timestamp
	}{
		{name: "DTS wins", header: ts.PESHeader{PTS: 9009, DTS: 3003}, want: 3003},
		{name: "PTS when DTS is absent", header: ts.PESHeader{PTS: 9009, DTS: ts.NoTimestamp}, want: 9009},
		{name: "none", header: ts.PESHeader{PTS: ts.NoTimestamp, DTS: ts.NoTimestamp}, want: ts.NoTimestamp},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.header.DecodeTime())
		})
	}
}
