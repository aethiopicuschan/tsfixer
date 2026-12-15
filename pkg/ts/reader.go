package ts

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

const (
	// readerBufferSize is the size of the buffer of a PacketReader.
	readerBufferSize = 256 << 10
	// lockWindow is the number of leading bytes searched for the first packet
	// and for the signs of an unsupported packet size.
	lockWindow = 64 << 10
	// lockPackets is the number of consecutive sync bytes required to trust a packet boundary.
	lockPackets = 5
	// maxEmptyReads is the number of consecutive empty reads tolerated from the source.
	maxEmptyReads = 100
)

// PacketReader reads 188-byte transport stream packets from a byte stream and
// re-synchronizes after garbage.
type PacketReader struct {
	r      io.Reader
	buf    []byte
	start  int
	end    int
	pos    int64 // input offset of buf[start]
	last   int64 // input offset of the packet most recently returned
	locked bool
	eof    bool
	err    error // sticky error of the source
	fatal  error // sticky error of the reader itself
	empty  int
}

// NewPacketReader creates a PacketReader that reads from r.
func NewPacketReader(r io.Reader) (pr *PacketReader) {
	pr = &PacketReader{r: r, buf: make([]byte, readerBufferSize)}
	return
}

// Next returns the next packet. The slice is valid until the next call.
// skipped is the number of input bytes discarded immediately before this
// packet (non-zero after a synchronization loss or leading garbage); it may
// also be non-zero together with an error when garbage ends the input.
//
// At the end of the input err is io.EOF; a trailing partial packet is
// discarded silently. If the input ends before any packet boundary was
// found, err is ErrSyncNotFound; the whole input is searched for one, with
// bounded memory. If the first 64 KiB look like a stream of 192 or 204 byte
// packets, err is ErrUnsupportedPacketSize. An empty input yields io.EOF.
//
// A boundary is trusted when five packets in a row start with a sync byte.
// At the very end of the input fewer packets can prove it: two suffice after
// garbage, so a single packet between garbage and the end of the input is
// discarded rather than taken from what may be more garbage.
// Errors of the underlying reader are joined with ErrFailedToRead and returned
// after every complete packet read before them.
func (pr *PacketReader) Next() (packet []byte, skipped int, err error) {
	if pr.fatal != nil {
		err = pr.fatal
		return
	}
	if !pr.locked {
		if skipped, err = pr.lock(); err != nil {
			pr.fatal = err
			return
		}
		pr.locked = true
	}
	for {
		if !pr.fill(PacketSize) {
			pr.pos += int64(pr.end - pr.start)
			pr.start = pr.end
			pr.fatal = io.EOF
			if pr.err != nil {
				pr.fatal = pr.err
			}
			err = pr.fatal
			return
		}
		if pr.buf[pr.start] == SyncByte {
			packet = pr.buf[pr.start : pr.start+PacketSize : pr.start+PacketSize]
			pr.last = pr.pos
			pr.start += PacketSize
			pr.pos += PacketSize
			return
		}
		skipped += pr.resync()
	}
}

// Offset returns the input byte offset of the packet most recently returned.
func (pr *PacketReader) Offset() (offset int64) {
	offset = pr.last
	return
}

// done reports whether the source will not deliver more bytes.
func (pr *PacketReader) done() (ok bool) {
	ok = pr.eof || pr.err != nil
	return
}

// fill reads until at least n bytes are buffered or the source ends, and
// reports whether n bytes are available. n must not exceed the buffer size.
func (pr *PacketReader) fill(n int) (ok bool) {
	for pr.end-pr.start < n && !pr.done() {
		if pr.end == len(pr.buf) {
			pr.end = copy(pr.buf, pr.buf[pr.start:pr.end])
			pr.start = 0
		}
		m, err := pr.r.Read(pr.buf[pr.end:])
		pr.end += m
		switch {
		case err == io.EOF:
			pr.eof = true
		case err != nil:
			pr.err = readError(err)
		case m == 0:
			pr.empty++
			if pr.empty >= maxEmptyReads {
				pr.err = readError(io.ErrNoProgress)
			}
		default:
			pr.empty = 0
		}
	}
	ok = pr.end-pr.start >= n
	return
}

// readError marks err as a read failure unless it already is one.
func readError(err error) (wrapped error) {
	wrapped = err
	if !errors.Is(err, tsferrors.ErrFailedToRead) {
		wrapped = errors.Join(tsferrors.ErrFailedToRead, err)
	}
	return
}

// aligned reports whether b holds count sync bytes at the given stride.
func aligned(b []byte, stride int, count int) (ok bool) {
	for k := range count {
		if k*stride >= len(b) || b[k*stride] != SyncByte {
			return
		}
	}
	ok = true
	return
}

// lock finds the first packet boundary and skips everything before it.
func (pr *PacketReader) lock() (skipped int, err error) {
	pr.fill(lockWindow + lockPackets*204)
	data := pr.buf[pr.start:pr.end]
	if len(data) == 0 {
		err = io.EOF
		if pr.err != nil {
			err = pr.err
		}
		return
	}
	limit := min(len(data), lockWindow)
	// find returns the first offset at which count packets of the given
	// stride are aligned; with short set, fewer complete packets suffice.
	find := func(stride int, short bool) (offset int, ok bool) {
		for o := 0; o < limit; o++ {
			i := bytes.IndexByte(data[o:limit], SyncByte)
			if i < 0 {
				return
			}
			o += i
			n := (len(data) - o) / stride
			if n >= lockPackets || (short && n >= 1) {
				if aligned(data[o:], stride, min(n, lockPackets)) {
					offset, ok = o, true
					return
				}
			}
		}
		return
	}
	offset, ok := find(PacketSize, false)
	if !ok {
		for _, stride := range []int{192, 204} {
			if _, unsupported := find(stride, false); unsupported {
				err = errors.Join(tsferrors.ErrUnsupportedPacketSize, fmt.Errorf("%d byte packets", stride))
				return
			}
		}
		// A very short input cannot prove its alignment with many packets.
		offset, ok = find(PacketSize, pr.done())
	}
	if ok {
		skipped = pr.advance(offset)
		return
	}
	if len(data) > limit {
		// The first window holds no packet boundary, as after a damaged
		// beginning: go on searching like after any later loss of
		// synchronization.
		skipped = pr.advance(limit) + pr.resync()
		if pr.fill(PacketSize) {
			return
		}
		skipped = 0
	}
	err = tsferrors.ErrSyncNotFound
	if pr.err != nil {
		err = pr.err
	}
	return
}

// resync discards bytes until a trustworthy packet boundary or the end of the
// input is reached and returns the number of discarded bytes.
func (pr *PacketReader) resync() (skipped int) {
	for {
		pr.fill(lockPackets * PacketSize)
		data := pr.buf[pr.start:pr.end]
		if len(data) < PacketSize {
			skipped += pr.advance(len(data))
			return
		}
		if data[0] == SyncByte {
			n := len(data) / PacketSize
			if (n >= lockPackets || (pr.done() && n >= 2)) && aligned(data, PacketSize, min(n, lockPackets)) {
				return
			}
		}
		i := bytes.IndexByte(data[1:], SyncByte)
		if i < 0 {
			skipped += pr.advance(len(data))
			continue
		}
		skipped += pr.advance(i + 1)
	}
}

// advance drops n buffered bytes.
func (pr *PacketReader) advance(n int) (dropped int) {
	pr.start += n
	pr.pos += int64(n)
	dropped = n
	return
}
