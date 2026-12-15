package tstest

import (
	"slices"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

// packet returns the packet with the given index of data.
func packet(data []byte, index int) (p []byte) {
	if index < 0 || (index+1)*ts.PacketSize > len(data) {
		panic("tstest: packet index out of range")
	}
	p = data[index*ts.PacketSize : (index+1)*ts.PacketSize]
	return
}

// Drop removes the packets with the given indices.
func Drop(data []byte, indices ...int) (out []byte) {
	for _, index := range indices {
		packet(data, index)
	}
	out = make([]byte, 0, len(data))
	for i := range len(data) / ts.PacketSize {
		if !slices.Contains(indices, i) {
			out = append(out, packet(data, i)...)
		}
	}
	return
}

// DropRange removes the packets from index from up to but not including to.
func DropRange(data []byte, from int, to int) (out []byte) {
	if from < 0 || from > to || to*ts.PacketSize > len(data) {
		panic("tstest: packet range out of range")
	}
	out = append([]byte{}, data[:from*ts.PacketSize]...)
	out = append(out, data[to*ts.PacketSize:]...)
	return
}

// DropOf removes the packets of pid whose position among the packets of that
// PID lies in [from, to); packets of other PIDs stay.
func DropOf(data []byte, pid uint16, from int, to int) (out []byte) {
	indices := PacketsOf(data, pid)
	if from < 0 || from > to || to > len(indices) {
		panic("tstest: packet range out of range")
	}
	out = Drop(data, indices[from:to]...)
	return
}

// SetTEI sets transport_error_indicator on the given packets.
func SetTEI(data []byte, indices ...int) (out []byte) {
	out = append([]byte{}, data...)
	for _, index := range indices {
		packet(out, index)[1] |= 0x80
	}
	return
}

// Corrupt inverts n bytes of the packet with the given index, starting at
// byte offset off within the packet.
func Corrupt(data []byte, index int, off int, n int) (out []byte) {
	if off < 0 || n < 0 || off+n > ts.PacketSize {
		panic("tstest: corruption out of range")
	}
	out = append([]byte{}, data...)
	p := packet(out, index)
	for i := off; i < off+n; i++ {
		p[i] ^= 0xFF
	}
	return
}

// Scramble sets transport_scrambling_control and garbles the payload of the given packets.
func Scramble(data []byte, indices ...int) (out []byte) {
	out = append([]byte{}, data...)
	for _, index := range indices {
		p := packet(out, index)
		header := ts.ParsePacket(p)
		p[3] |= 0x80
		for i := header.PayloadOffset; i < ts.PacketSize; i++ {
			p[i] ^= 0xA5
		}
	}
	return
}

// Duplicate repeats the packet at index once.
func Duplicate(data []byte, index int) (out []byte) {
	p := packet(data, index)
	end := (index + 1) * ts.PacketSize
	out = append([]byte{}, data[:end]...)
	out = append(out, p...)
	out = append(out, data[end:]...)
	return
}

// CutBytes removes n bytes starting at byte offset off, breaking packet alignment.
func CutBytes(data []byte, off int, n int) (out []byte) {
	if off < 0 || n < 0 || off+n > len(data) {
		panic("tstest: cut out of range")
	}
	out = append([]byte{}, data[:off]...)
	out = append(out, data[off+n:]...)
	return
}
