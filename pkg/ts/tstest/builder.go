// Package tstest builds and damages synthetic MPEG-2 transport streams for
// tests. Everything is deterministic and pure Go. Functions never modify
// their input and panic when they are misused.
package tstest

import (
	"fmt"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

// Builder assembles a synthetic transport stream packet by packet.
type Builder struct {
	data     []byte
	counters map[uint16]uint8
	programs []ts.Program
}

// NewBuilder creates an empty Builder.
func NewBuilder() (b *Builder) {
	b = &Builder{counters: map[uint16]uint8{}}
	return
}

// AddProgram registers a program, or replaces the registered program with the
// same number; PSI emits it from then on. A zero PMTPID is not allowed.
func (b *Builder) AddProgram(program ts.Program) (self *Builder) {
	self = b
	if program.PMTPID == 0 {
		panic("tstest: program without PMT PID")
	}
	for i := range b.programs {
		if b.programs[i].Number == program.Number {
			b.programs[i] = program
			return
		}
	}
	b.programs = append(b.programs, program)
	return
}

// RemoveProgram unregisters the program with the given number.
func (b *Builder) RemoveProgram(number uint16) (self *Builder) {
	self = b
	for i := range b.programs {
		if b.programs[i].Number == number {
			b.programs = append(b.programs[:i:i], b.programs[i+1:]...)
			return
		}
	}
	return
}

// PSI appends one PAT packet and one PMT packet per registered program.
func (b *Builder) PSI() (self *Builder) {
	self = b
	entries := make([]ts.PATEntry, 0, len(b.programs))
	for _, program := range b.programs {
		entries = append(entries, ts.PATEntry{Number: program.Number, PMTPID: program.PMTPID})
	}
	b.Section(ts.PIDPAT, PAT(1, uint8(len(b.programs))&0x1F, entries...))
	for _, program := range b.programs {
		b.Section(program.PMTPID, PMT(program))
	}
	return
}

// Section appends one packet carrying a single PSI section on pid.
func (b *Builder) Section(pid uint16, section []byte) (self *Builder) {
	self = b
	if len(section) > ts.PacketSize-5 {
		panic("tstest: section does not fit one packet")
	}
	packet := make([]byte, ts.PacketSize)
	packet[0] = ts.SyncByte
	packet[1] = 0x40 | byte(pid>>8&0x1F)
	packet[2] = byte(pid)
	packet[3] = 0x10 | b.nextCC(pid)
	n := 5 + copy(packet[5:], section)
	for i := n; i < len(packet); i++ {
		packet[i] = 0xFF
	}
	b.data = append(b.data, packet...)
	return
}

// PCR appends an adaptation-only packet carrying pcr on pid.
func (b *Builder) PCR(pid uint16, pcr ts.PCR) (self *Builder) {
	self = b
	packet := make([]byte, ts.PacketSize)
	packet[0] = ts.SyncByte
	packet[1] = byte(pid >> 8 & 0x1F)
	packet[2] = byte(pid)
	// The counter of a packet without payload repeats the previous value.
	packet[3] = 0x20 | (b.counters[pid]-1)&0x0F
	packet[4] = ts.PacketSize - 5
	packet[5] = 0x10
	putPCR(packet[6:12], pcr)
	for i := 12; i < len(packet); i++ {
		packet[i] = 0xFF
	}
	b.data = append(b.data, packet...)
	return
}

// PES appends the packets of one PES packet on pid and returns the indices of
// the first and last packet. Packetization is done by ts.AppendPackets, the
// packetizer of ts.Emitter.
func (b *Builder) PES(pid uint16, pes ts.PES) (first int, last int) {
	first, last = b.PESWithPCR(pid, pes, nil)
	return
}

// PESWithPCR is like PES but puts a PCR into the adaptation field of some
// packets (PCR carried on the elementary stream PID). The keys of pcrs are
// packet numbers within the PES packet, 0 being its first packet.
func (b *Builder) PESWithPCR(pid uint16, pes ts.PES, pcrs map[int]ts.PCR) (first int, last int) {
	cc := b.counters[pid]
	packets := Packetize(pid, pes, &cc, pcrs)
	b.counters[pid] = cc
	first = b.Len()
	for _, packet := range packets {
		b.data = append(b.data, packet...)
	}
	last = b.Len() - 1
	return
}

// Null appends n null packets.
func (b *Builder) Null(n int) (self *Builder) {
	self = b
	for range n {
		b.data = append(b.data, ts.NullPacket()...)
	}
	return
}

// Raw appends an arbitrary 188-byte packet.
func (b *Builder) Raw(packet []byte) (self *Builder) {
	self = b
	if len(packet) != ts.PacketSize {
		panic("tstest: packet is not 188 bytes long")
	}
	b.data = append(b.data, packet...)
	return
}

// SetCC overrides the next continuity_counter the Builder uses for pid.
func (b *Builder) SetCC(pid uint16, cc uint8) (self *Builder) {
	self = b
	b.counters[pid] = cc & 0x0F
	return
}

// Len returns the number of packets appended so far.
func (b *Builder) Len() (n int) {
	n = len(b.data) / ts.PacketSize
	return
}

// Bytes returns a copy of the stream built so far.
func (b *Builder) Bytes() (data []byte) {
	data = append([]byte{}, b.data...)
	return
}

// nextCC returns the counter for the next packet with payload on pid.
func (b *Builder) nextCC(pid uint16) (cc uint8) {
	cc = b.counters[pid]
	b.counters[pid] = (cc + 1) & 0x0F
	return
}

// putPCR encodes pcr into the 6 bytes of dst.
func putPCR(dst []byte, pcr ts.PCR) {
	base, extension := int64(pcr)/300, int64(pcr)%300
	dst[0] = byte(base >> 25)
	dst[1] = byte(base >> 17)
	dst[2] = byte(base >> 9)
	dst[3] = byte(base >> 1)
	dst[4] = byte(base&1)<<7 | 0x7E | byte(extension>>8)
	dst[5] = byte(extension)
}

// Packetize returns the packets of one PES packet on pid, numbering
// continuity counters from *cc and advancing it. pcrs optionally places a
// PCR into the packets with the given numbers (see Builder.PESWithPCR);
// without it the result is exactly what ts.AppendPackets produces.
func Packetize(pid uint16, pes ts.PES, cc *uint8, pcrs map[int]ts.PCR) (packets [][]byte) {
	if len(pcrs) == 0 {
		data, next, err := ts.AppendPackets(nil, pid, *cc, pes)
		if err != nil {
			panic(fmt.Sprintf("tstest: %v", err))
		}
		*cc = next
		packets = Split(data)
		return
	}
	header := pes.RawHeader
	if header == nil {
		var err error
		if header, err = ts.AppendPESHeader(nil, pes.Header, len(pes.Payload)); err != nil {
			panic(fmt.Sprintf("tstest: %v", err))
		}
	}
	data := append(append([]byte{}, header...), pes.Payload...)
	for i := 0; i == 0 || len(data) > 0; i++ {
		packet := make([]byte, ts.PacketSize)
		packet[0] = ts.SyncByte
		packet[1] = byte(pid >> 8 & 0x1F)
		if i == 0 {
			packet[1] |= 0x40
		}
		packet[2] = byte(pid)
		pcr, hasPCR := pcrs[i]
		randomAccess := i == 0 && pes.RandomAccess
		room := ts.PacketSize - 4
		switch {
		case hasPCR:
			room -= 8
		case randomAccess:
			room -= 2
		}
		n := min(room, len(data))
		offset := ts.PacketSize - n
		packet[3] = 0x10 | *cc
		*cc = (*cc + 1) & 0x0F
		if offset > 4 {
			packet[3] |= 0x20
			packet[4] = byte(offset - 5)
			if offset > 5 {
				for j := 5; j < offset; j++ {
					packet[j] = 0xFF
				}
				packet[5] = 0
				if randomAccess {
					packet[5] |= 0x40
				}
				if hasPCR {
					packet[5] |= 0x10
					putPCR(packet[6:12], pcr)
				}
			}
		}
		copy(packet[offset:], data[:n])
		data = data[n:]
		packets = append(packets, packet)
	}
	return
}

// Split cuts data into its 188-byte packets. The packets alias data.
func Split(data []byte) (packets [][]byte) {
	if len(data)%ts.PacketSize != 0 {
		panic("tstest: data is not packet aligned")
	}
	for i := 0; i < len(data); i += ts.PacketSize {
		packets = append(packets, data[i:i+ts.PacketSize:i+ts.PacketSize])
	}
	return
}

// Interleave merges packet sequences into one stream, spreading each sequence
// evenly while keeping its internal order.
func Interleave(sequences ...[][]byte) (data []byte) {
	total := 0
	for _, sequence := range sequences {
		total += len(sequence)
	}
	next := make([]int, len(sequences))
	for range total {
		best := -1
		bestPosition := 0.0
		for i, sequence := range sequences {
			if next[i] == len(sequence) {
				continue
			}
			position := (float64(next[i]) + 0.5) / float64(len(sequence))
			if best < 0 || position < bestPosition {
				best, bestPosition = i, position
			}
		}
		data = append(data, sequences[best][next[best]]...)
		next[best]++
	}
	return
}

// PAT returns a complete PAT section with a valid CRC.
func PAT(transportStreamID uint16, version uint8, entries ...ts.PATEntry) (section []byte) {
	section = []byte{0x00, 0, 0, byte(transportStreamID >> 8), byte(transportStreamID), 0xC1 | version&0x1F<<1, 0, 0}
	for _, entry := range entries {
		section = append(section, byte(entry.Number>>8), byte(entry.Number), 0xE0|byte(entry.PMTPID>>8), byte(entry.PMTPID))
	}
	section = finishSection(section)
	return
}

// PMT returns a complete PMT section for program with a valid CRC.
func PMT(program ts.Program) (section []byte) {
	section = []byte{
		0x02, 0, 0, byte(program.Number >> 8), byte(program.Number), 0xC1 | program.Version&0x1F<<1, 0, 0,
		0xE0 | byte(program.PCRPID>>8), byte(program.PCRPID),
		0xF0 | byte(len(program.Descriptors)>>8), byte(len(program.Descriptors)),
	}
	section = append(section, program.Descriptors...)
	for _, stream := range program.Streams {
		section = append(section, stream.Type, 0xE0|byte(stream.PID>>8), byte(stream.PID),
			0xF0|byte(len(stream.Descriptors)>>8), byte(len(stream.Descriptors)))
		section = append(section, stream.Descriptors...)
	}
	section = finishSection(section)
	return
}

// finishSection fills in section_length and appends the CRC.
func finishSection(section []byte) (out []byte) {
	length := len(section) - 3 + 4
	section[1] = 0xB0 | byte(length>>8)
	section[2] = byte(length)
	crc := ts.CRC32(section)
	out = append(section, byte(crc>>24), byte(crc>>16), byte(crc>>8), byte(crc))
	return
}
