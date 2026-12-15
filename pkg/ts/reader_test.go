package ts_test

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

// numberedPackets returns n packets on PID 0x100 whose payload encodes their index.
func numberedPackets(n int) []byte {
	data := make([]byte, 0, n*ts.PacketSize)
	for i := range n {
		packet := rawPacket(0x47, 0x01, 0x00, 0x10|byte(i&0x0F), byte(i>>8), byte(i))
		for j := 6; j < ts.PacketSize; j++ {
			// Avoid 0x47 so that the payload never looks like a sync byte.
			packet[j] = byte(i+j)%0x40 + 0x80
		}
		data = append(data, packet...)
	}
	return data
}

// withStride pads every packet of data to the given size, putting pad bytes in front.
func withStride(data []byte, stride int, front int) []byte {
	var out []byte
	for _, packet := range tstest.Split(data) {
		out = append(out, make([]byte, front)...)
		out = append(out, packet...)
		out = append(out, make([]byte, stride-front-ts.PacketSize)...)
	}
	return out
}

// readPackets drains a PacketReader and returns the packet numbers, the
// skipped byte counts that were not zero, and the final error.
func readPackets(r io.Reader) (numbers []int, skips []int, offsets []int64, err error) {
	reader := ts.NewPacketReader(r)
	for {
		packet, skipped, nextErr := reader.Next()
		if skipped > 0 {
			skips = append(skips, skipped)
		}
		if nextErr != nil {
			err = nextErr
			return
		}
		numbers = append(numbers, int(packet[4])<<8|int(packet[5]))
		offsets = append(offsets, reader.Offset())
	}
}

// sequence returns the integers from, from+1, ..., to-1.
func sequence(from int, to int) []int {
	var out []int
	for i := from; i < to; i++ {
		out = append(out, i)
	}
	return out
}

func TestPacketReader(t *testing.T) {
	t.Parallel()

	data := numberedPackets(40)
	falseSync := numberedPackets(40)
	for i := range 40 {
		falseSync[i*ts.PacketSize+100+i%7] = 0x47
	}
	badSync := numberedPackets(40)
	badSync[10*ts.PacketSize] = 0x00

	testcases := []struct {
		name        string
		input       []byte
		wantNumbers []int
		wantSkips   []int
		wantErr     error
	}{
		{
			name:        "aligned",
			input:       data,
			wantNumbers: sequence(0, 40),
		},
		{
			name:    "empty",
			input:   nil,
			wantErr: io.EOF,
		},
		{
			name:        "single packet",
			input:       data[:ts.PacketSize],
			wantNumbers: sequence(0, 1),
		},
		{
			name:        "leading garbage",
			input:       append([]byte("garbage\x47 in front"), data...),
			wantNumbers: sequence(0, 40),
			wantSkips:   []int{17},
		},
		{
			name:        "starts in the middle of a packet",
			input:       data[100:],
			wantNumbers: sequence(1, 40),
			wantSkips:   []int{88},
		},
		{
			name:        "trailing partial packet",
			input:       data[:20*ts.PacketSize+50],
			wantNumbers: sequence(0, 20),
		},
		{
			name:        "bytes cut in the middle",
			input:       tstest.CutBytes(data, 10*ts.PacketSize+50, 100),
			wantNumbers: append(sequence(0, 11), sequence(12, 40)...),
			wantSkips:   []int{88},
		},
		{
			name:        "single corrupted sync byte costs one packet",
			input:       badSync,
			wantNumbers: append(sequence(0, 10), sequence(11, 40)...),
			wantSkips:   []int{ts.PacketSize},
		},
		{
			name:        "sync bytes inside the payload",
			input:       tstest.CutBytes(falseSync, 10*ts.PacketSize+50, 20),
			wantNumbers: append(sequence(0, 11), sequence(12, 40)...),
			wantSkips:   []int{168},
		},
		{
			name:        "garbage at the end",
			input:       append(append([]byte{}, data...), bytes.Repeat([]byte{0x00}, 300)...),
			wantNumbers: sequence(0, 40),
			wantSkips:   []int{300},
		},
		{
			name:    "text",
			input:   []byte("tsfixer"),
			wantErr: tsferrors.ErrSyncNotFound,
		},
		{
			name:    "zero bytes",
			input:   make([]byte, 100000),
			wantErr: tsferrors.ErrSyncNotFound,
		},
		{
			name:    "sync bytes that never align",
			input:   bytes.Repeat(append([]byte{0x47}, make([]byte, 100)...), 2000),
			wantErr: tsferrors.ErrSyncNotFound,
		},
		{
			name:        "leading garbage just longer than the first window",
			input:       append(make([]byte, 66000), data...),
			wantNumbers: sequence(0, 40),
			wantSkips:   []int{66000},
		},
		{
			name:        "leading garbage much longer than the first window",
			input:       append(bytes.Repeat([]byte{0x47, 0x00, 0x11, 0x22, 0x33}, 60000), data...),
			wantNumbers: sequence(0, 40),
			wantSkips:   []int{300000},
		},
		{
			name:        "few packets right behind the first window",
			input:       append(make([]byte, 65600), data[:2*ts.PacketSize]...),
			wantNumbers: sequence(0, 2),
			wantSkips:   []int{65600},
		},
		{
			name:    "a single packet behind long garbage is not trusted",
			input:   append(make([]byte, 66000), data[:ts.PacketSize]...),
			wantErr: tsferrors.ErrSyncNotFound,
		},
		{
			name:    "192 byte packets with a leading time stamp",
			input:   withStride(data, 192, 4),
			wantErr: tsferrors.ErrUnsupportedPacketSize,
		},
		{
			name:    "204 byte packets with trailing parity",
			input:   withStride(data, 204, 0),
			wantErr: tsferrors.ErrUnsupportedPacketSize,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			wrappers := map[string]func(r io.Reader) io.Reader{
				"plain":    func(r io.Reader) io.Reader { return r },
				"one byte": iotest.OneByteReader,
				"half":     iotest.HalfReader,
				"data err": iotest.DataErrReader,
			}
			for name, wrap := range wrappers {
				numbers, skips, offsets, err := readPackets(wrap(bytes.NewReader(tc.input)))
				assert.Equal(t, tc.wantNumbers, numbers, name)
				assert.Equal(t, tc.wantSkips, skips, name)
				if tc.wantErr != nil {
					assert.ErrorIs(t, err, tc.wantErr, name)
				} else {
					assert.Equal(t, io.EOF, err, name)
				}
				for i, offset := range offsets {
					assert.Equal(t, byte(ts.SyncByte), tc.input[offset], name)
					assert.Equal(t, byte(numbers[i]), tc.input[offset+5], name)
				}
			}
		})
	}
}

func TestPacketReader_SourceError(t *testing.T) {
	t.Parallel()

	errSource := errors.New("source failed")
	data := numberedPackets(40)

	testcases := []struct {
		name        string
		reader      io.Reader
		wantNumbers []int
		wantErr     error
	}{
		{
			name:    "error at once",
			reader:  iotest.ErrReader(errSource),
			wantErr: errSource,
		},
		{
			name:        "error after some packets",
			reader:      io.MultiReader(bytes.NewReader(data[:10*ts.PacketSize+7]), iotest.ErrReader(errSource)),
			wantNumbers: sequence(0, 10),
			wantErr:     errSource,
		},
		{
			name:        "error already marked as a read failure is not wrapped twice",
			reader:      io.MultiReader(bytes.NewReader(data), iotest.ErrReader(errors.Join(tsferrors.ErrFailedToRead, errSource))),
			wantNumbers: sequence(0, 40),
			wantErr:     errSource,
		},
		{
			name:    "source that never makes progress",
			reader:  neverReader{},
			wantErr: io.ErrNoProgress,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			reader := ts.NewPacketReader(tc.reader)
			var numbers []int
			var err error
			for {
				var packet []byte
				if packet, _, err = reader.Next(); err != nil {
					break
				}
				numbers = append(numbers, int(packet[4])<<8|int(packet[5]))
			}
			assert.Equal(t, tc.wantNumbers, numbers)
			assert.ErrorIs(t, err, tc.wantErr)
			assert.ErrorIs(t, err, tsferrors.ErrFailedToRead)
			assert.Len(t, errorLeaves(err, tsferrors.ErrFailedToRead), 1)

			// The error is sticky.
			_, _, again := reader.Next()
			assert.Equal(t, err, again)
		})
	}
}

// neverReader returns no data and no error.
type neverReader struct{}

func (neverReader) Read(p []byte) (int, error) {
	return 0, nil
}

// errorLeaves returns the occurrences of target in the tree of err.
func errorLeaves(err error, target error) []error {
	if err == target {
		return []error{err}
	}
	var leaves []error
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, child := range joined.Unwrap() {
			leaves = append(leaves, errorLeaves(child, target)...)
		}
	}
	return leaves
}
