package ts_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

func TestParsePAT(t *testing.T) {
	t.Parallel()

	valid := tstest.PAT(0x7FE1, 3, ts.PATEntry{Number: 0, PMTPID: 0x10}, ts.PATEntry{Number: 0x400, PMTPID: 0x1F0}, ts.PATEntry{Number: 0x401, PMTPID: 0x1FC8})
	corrupt := append([]byte{}, valid...)
	corrupt[9] ^= 0x01
	odd := append([]byte{}, valid[:len(valid)-6]...)
	odd[2] -= 2
	crc := ts.CRC32(odd[:len(odd)-4])
	odd[len(odd)-4], odd[len(odd)-3], odd[len(odd)-2], odd[len(odd)-1] = byte(crc>>24), byte(crc>>16), byte(crc>>8), byte(crc)

	testcases := []struct {
		name        string
		section     []byte
		wantEntries []ts.PATEntry
		wantVersion uint8
		wantErr     bool
	}{
		{
			name:        "programs in table order without the NIT entry",
			section:     valid,
			wantEntries: []ts.PATEntry{{Number: 0x400, PMTPID: 0x1F0}, {Number: 0x401, PMTPID: 0x1FC8}},
			wantVersion: 3,
		},
		{name: "no programs", section: tstest.PAT(1, 0)},
		{name: "CRC mismatch", section: corrupt, wantErr: true},
		{name: "truncated", section: valid[:len(valid)-1], wantErr: true},
		{name: "too short", section: valid[:8], wantErr: true},
		{name: "program loop not a multiple of four", section: odd, wantErr: true},
		{name: "PMT is not a PAT", section: tstest.PMT(ts.Program{Number: 1}), wantErr: true},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			entries, version, err := ts.ParsePAT(tc.section)
			if tc.wantErr {
				assert.ErrorIs(t, err, tsferrors.ErrInvalidSection)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tc.wantEntries, entries)
			assert.Equal(t, tc.wantVersion, version)
		})
	}
}

func TestParsePMT(t *testing.T) {
	t.Parallel()

	program := ts.Program{
		Number:      0x400,
		PCRPID:      0x1FF,
		Version:     5,
		Descriptors: []byte{0x09, 0x04, 0x00, 0x05, 0xE0, 0x31},
		Streams: []ts.Stream{
			{PID: 0x100, Type: ts.StreamTypeMPEG2Video, Descriptors: []byte{0x52, 0x01, 0x00}},
			{PID: 0x110, Type: ts.StreamTypeAACADTS, Descriptors: []byte{}},
			{PID: 0x130, Type: ts.StreamTypePrivatePES, Descriptors: []byte{0x52, 0x01, 0x30}},
		},
	}
	valid := tstest.PMT(program)
	corrupt := append([]byte{}, valid...)
	corrupt[len(corrupt)-1] ^= 0x80
	fix := func(section []byte) []byte {
		crc := ts.CRC32(section[:len(section)-4])
		section[len(section)-4], section[len(section)-3], section[len(section)-2], section[len(section)-1] = byte(crc>>24), byte(crc>>16), byte(crc>>8), byte(crc)
		return section
	}
	longInfo := append([]byte{}, valid...)
	longInfo[10], longInfo[11] = 0xF3, 0xFF
	longES := append([]byte{}, valid...)
	longES[len(longES)-4-3-2] = 0xF1

	testcases := []struct {
		name    string
		section []byte
		want    ts.Program
		wantErr bool
	}{
		{name: "streams and descriptors", section: valid, want: program},
		{name: "no streams", section: tstest.PMT(ts.Program{Number: 7, PCRPID: ts.PIDNull}), want: ts.Program{Number: 7, PCRPID: ts.PIDNull, Descriptors: []byte{}}},
		{name: "CRC mismatch", section: corrupt, wantErr: true},
		{name: "PAT is not a PMT", section: tstest.PAT(1, 0), wantErr: true},
		{name: "program_info_length out of range", section: fix(longInfo), wantErr: true},
		{name: "ES_info_length out of range", section: fix(longES), wantErr: true},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := ts.ParsePMT(tc.section)
			if tc.wantErr {
				assert.ErrorIs(t, err, tsferrors.ErrInvalidSection)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// sectionPackets packs raw PSI payload bytes (pointer_field included) into
// packets on pid, numbering counters from 0.
func sectionPackets(pid uint16, payload []byte) []byte {
	var out []byte
	for i := 0; len(payload) > 0; i++ {
		header := []byte{0x47, byte(pid >> 8), byte(pid), 0x10 | byte(i&0x0F)}
		if i == 0 {
			header[1] |= 0x40
		}
		packet := rawPacket(header...)
		n := copy(packet[4:], payload)
		payload = payload[n:]
		out = append(out, packet...)
	}
	return out
}

func TestTransformer_PSIAssembly(t *testing.T) {
	t.Parallel()

	const pmtPID = 0x1F0
	pat := tstest.PAT(1, 0, ts.PATEntry{Number: 1, PMTPID: pmtPID})
	program := ts.Program{Number: 1, PMTPID: pmtPID, PCRPID: ts.PIDNull, Descriptors: []byte{}}
	for i := range 60 {
		program.Streams = append(program.Streams, ts.Stream{PID: 0x200 + uint16(i), Type: ts.StreamTypeAACADTS, Descriptors: []byte{0x52, 0x01, byte(i)}})
	}
	pmt := tstest.PMT(program)
	assert.Greater(t, len(pmt), 2*ts.PacketSize)
	small := ts.Program{Number: 1, PMTPID: pmtPID, PCRPID: ts.PIDNull, Descriptors: []byte{}, Streams: program.Streams[:2]}
	other := ts.Program{Number: 2, PMTPID: pmtPID, PCRPID: ts.PIDNull, Descriptors: []byte{}, Streams: []ts.Stream{{PID: 0x300, Type: ts.StreamTypeMPEG2Video, Descriptors: []byte{}}}}
	next := small
	next.Streams = nil
	nextSection := tstest.PMT(next)
	nextSection[5] &^= 0x01
	crc := ts.CRC32(nextSection[:len(nextSection)-4])
	copy(nextSection[len(nextSection)-4:], []byte{byte(crc >> 24), byte(crc >> 16), byte(crc >> 8), byte(crc)})
	corrupt := tstest.PMT(small)
	corrupt[len(corrupt)-1] ^= 0xFF

	patPackets := sectionPackets(ts.PIDPAT, append([]byte{0}, pat...))
	join := func(parts ...[]byte) []byte {
		return bytes.Join(parts, nil)
	}

	testcases := []struct {
		name  string
		input []byte
		want  []ts.Program
	}{
		{
			name:  "section spanning packets",
			input: join(patPackets, sectionPackets(pmtPID, append([]byte{0}, pmt...))),
			want:  []ts.Program{program},
		},
		{
			name:  "pointer_field skips the tail of a previous section",
			input: join(patPackets, sectionPackets(pmtPID, join([]byte{5, 1, 2, 3, 4, 5}, tstest.PMT(small)))),
			want:  []ts.Program{small},
		},
		{
			name: "two sections in one packet",
			input: join(
				sectionPackets(ts.PIDPAT, append([]byte{0}, tstest.PAT(1, 0, ts.PATEntry{Number: 1, PMTPID: pmtPID}, ts.PATEntry{Number: 2, PMTPID: pmtPID})...)),
				sectionPackets(pmtPID, join([]byte{0}, tstest.PMT(small), tstest.PMT(other))),
			),
			want: []ts.Program{small, other},
		},
		{
			name:  "PMT of a program that is not in the PAT is ignored",
			input: join(patPackets, sectionPackets(pmtPID, append([]byte{0}, tstest.PMT(other)...))),
		},
		{
			name:  "PMT with a bad CRC is ignored",
			input: join(patPackets, sectionPackets(pmtPID, append([]byte{0}, corrupt...))),
		},
		{
			name:  "PMT announced as next is ignored",
			input: join(patPackets, sectionPackets(pmtPID, append([]byte{0}, nextSection...))),
		},
		{
			name:  "section with a lost packet is ignored",
			input: tstest.Drop(join(patPackets, sectionPackets(pmtPID, append([]byte{0}, pmt...))), 2),
		},
		{
			name: "identical PMT is offered once",
			input: join(patPackets,
				sectionPackets(pmtPID, append([]byte{0}, tstest.PMT(small)...)),
				tstest.Split(sectionPackets(pmtPID, append([]byte{0, 0}, tstest.PMT(small)...)))[0][:3], []byte{0x11},
				append([]byte{0}, tstest.PMT(small)...), bytes.Repeat([]byte{0xFF}, ts.PacketSize-5-len(tstest.PMT(small))),
			),
			want: []ts.Program{small},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var got []ts.Program
			seen := map[uint16]bool{}
			transformer := ts.NewTransformer(bytes.NewReader(tc.input), ts.Config{
				Select: func(program ts.Program, stream ts.Stream) ts.Handler {
					if !seen[program.Number] {
						seen[program.Number] = true
						got = append(got, program)
					}
					return nil
				},
			})
			output, err := io.ReadAll(transformer)
			assert.NoError(t, err)
			assert.Equal(t, tc.input, output)
			assert.Equal(t, tc.want, got)
		})
	}
}
