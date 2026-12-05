package ts

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

const (
	// tableIDPAT is the table_id of a program association section.
	tableIDPAT = 0x00
	// tableIDPMT is the table_id of a program map section.
	tableIDPMT = 0x02
	// maxSectionLength is the largest section_length allowed for PAT and PMT.
	maxSectionLength = 1021
)

// Stream describes one elementary stream listed in a PMT.
type Stream struct {
	// PID is the elementary_PID.
	PID uint16
	// Type is the stream_type.
	Type uint8
	// Descriptors holds the raw ES_info descriptor loop.
	Descriptors []byte
}

// Program describes one program as announced by its PMT.
type Program struct {
	// Number is the program_number.
	Number uint16
	// PMTPID is the PID that carries the PMT of this program. ParsePMT cannot
	// know it and leaves it zero.
	PMTPID uint16
	// PCRPID is the PCR_PID of this program (0x1FFF if none).
	PCRPID uint16
	// Version is the version_number of the PMT.
	Version uint8
	// Descriptors holds the raw program_info descriptor loop.
	Descriptors []byte
	// Streams lists the elementary streams in PMT order.
	Streams []Stream
}

// PATEntry is one program listed in a PAT.
type PATEntry struct {
	// Number is the program_number.
	Number uint16
	// PMTPID is the PID that carries the PMT of the program.
	PMTPID uint16
}

// checkSection validates the generic syntax and the CRC of a PSI section.
func checkSection(section []byte, tableID uint8) (err error) {
	switch {
	case len(section) < 12:
		err = errors.Join(tsferrors.ErrInvalidSection, errors.New("section too short"))
	case section[0] != tableID:
		err = errors.Join(tsferrors.ErrInvalidSection, fmt.Errorf("unexpected table_id 0x%02X", section[0]))
	case section[1]&0x80 == 0:
		err = errors.Join(tsferrors.ErrInvalidSection, errors.New("section_syntax_indicator is not set"))
	case sectionSize(section) != len(section) || len(section)-3 > maxSectionLength:
		err = errors.Join(tsferrors.ErrInvalidSection, errors.New("section_length mismatch"))
	case CRC32(section) != 0:
		err = errors.Join(tsferrors.ErrInvalidSection, errors.New("CRC mismatch"))
	}
	return
}

// sectionSize returns the total size announced by the header of a section,
// which must hold at least 3 bytes.
func sectionSize(section []byte) (size int) {
	size = 3 + (int(section[1]&0x0F)<<8 | int(section[2]))
	return
}

// ParsePAT parses one complete PAT section (table_id through CRC_32) and
// returns its programs in table order, skipping the NIT entry
// (program_number 0). It fails if the syntax or the CRC is invalid.
func ParsePAT(section []byte) (entries []PATEntry, version uint8, err error) {
	if err = checkSection(section, tableIDPAT); err != nil {
		return
	}
	version = section[5] >> 1 & 0x1F
	body := section[8 : len(section)-4]
	if len(body)%4 != 0 {
		err = errors.Join(tsferrors.ErrInvalidSection, errors.New("truncated program loop"))
		return
	}
	for i := 0; i < len(body); i += 4 {
		number := uint16(body[i])<<8 | uint16(body[i+1])
		if number == 0 {
			continue
		}
		entries = append(entries, PATEntry{Number: number, PMTPID: uint16(body[i+2]&0x1F)<<8 | uint16(body[i+3])})
	}
	return
}

// ParsePMT parses one complete PMT section (table_id through CRC_32).
// It fails if the syntax or the CRC is invalid.
func ParsePMT(section []byte) (program Program, err error) {
	if err = checkSection(section, tableIDPMT); err != nil {
		return
	}
	end := len(section) - 4
	if end < 12 {
		err = errors.Join(tsferrors.ErrInvalidSection, errors.New("section too short"))
		return
	}
	program.Number = uint16(section[3])<<8 | uint16(section[4])
	program.Version = section[5] >> 1 & 0x1F
	program.PCRPID = uint16(section[8]&0x1F)<<8 | uint16(section[9])
	pos := 12 + (int(section[10]&0x0F)<<8 | int(section[11]))
	if pos > end {
		err = errors.Join(tsferrors.ErrInvalidSection, errors.New("program_info_length out of range"))
		return
	}
	program.Descriptors = bytes.Clone(section[12:pos])
	for pos < end {
		if pos+5 > end {
			err = errors.Join(tsferrors.ErrInvalidSection, errors.New("truncated stream loop"))
			return
		}
		stream := Stream{
			Type: section[pos],
			PID:  uint16(section[pos+1]&0x1F)<<8 | uint16(section[pos+2]),
		}
		next := pos + 5 + (int(section[pos+3]&0x0F)<<8 | int(section[pos+4]))
		if next > end {
			err = errors.Join(tsferrors.ErrInvalidSection, errors.New("ES_info_length out of range"))
			return
		}
		stream.Descriptors = bytes.Clone(section[pos+5 : next])
		program.Streams = append(program.Streams, stream)
		pos = next
	}
	return
}

// sectionAssembler collects the PSI sections carried on one PID.
type sectionAssembler struct {
	buf    []byte
	active bool
}

// reset drops a partially received section, e.g. after a packet loss.
func (a *sectionAssembler) reset() {
	a.buf = a.buf[:0]
	a.active = false
}

// feed consumes the payload of one packet and calls emit for every complete
// section. The slice given to emit is only valid during the call.
func (a *sectionAssembler) feed(payload []byte, pusi bool, emit func(section []byte)) {
	if !pusi {
		if a.active {
			a.buf = append(a.buf, payload...)
			a.extract(emit)
		}
		return
	}
	if len(payload) == 0 || 1+int(payload[0]) > len(payload) {
		a.reset()
		return
	}
	pointer := 1 + int(payload[0])
	if a.active {
		a.buf = append(a.buf, payload[1:pointer]...)
		a.extract(emit)
	}
	a.buf = append(a.buf[:0], payload[pointer:]...)
	a.active = true
	a.extract(emit)
}

// extract emits every complete section at the front of the buffer.
func (a *sectionAssembler) extract(emit func(section []byte)) {
	for a.active {
		if len(a.buf) == 0 {
			return
		}
		if a.buf[0] == 0xFF {
			// Stuffing fills the rest of the packet.
			a.reset()
			return
		}
		if len(a.buf) < 3 {
			return
		}
		size := sectionSize(a.buf)
		if len(a.buf) < size {
			return
		}
		emit(a.buf[:size])
		a.buf = a.buf[:copy(a.buf, a.buf[size:])]
	}
}

// psiTracker follows the PAT and the PMTs of a transport stream.
type psiTracker struct {
	patVersion  int
	patSections map[uint8][]PATEntry
	pat         []PATEntry
	raw         map[uint16][]byte
	programs    map[uint16]Program
	assemblers  map[uint16]*sectionAssembler
}

// newPSITracker creates a tracker that knows only the PAT PID.
func newPSITracker() (p *psiTracker) {
	p = &psiTracker{
		patVersion:  -1,
		patSections: map[uint8][]PATEntry{},
		raw:         map[uint16][]byte{},
		programs:    map[uint16]Program{},
		assemblers:  map[uint16]*sectionAssembler{PIDPAT: {}},
	}
	return
}

// section interprets one section received on pid and reports whether the set
// of programs or one of their definitions changed.
func (p *psiTracker) section(pid uint16, section []byte) (changed bool) {
	if len(section) < 8 || section[5]&0x01 == 0 {
		// Too short, or current_next_indicator announces a future table.
		return
	}
	if pid == PIDPAT {
		changed = p.patSection(section)
		return
	}
	if section[0] != tableIDPMT {
		return
	}
	number := uint16(section[3])<<8 | uint16(section[4])
	if !slices.Contains(p.pat, PATEntry{Number: number, PMTPID: pid}) || bytes.Equal(p.raw[number], section) {
		return
	}
	program, err := ParsePMT(section)
	if err != nil {
		return
	}
	program.PMTPID = pid
	p.raw[number] = bytes.Clone(section)
	p.programs[number] = program
	changed = true
	return
}

// patSection interprets one PAT section and reports whether the program list changed.
func (p *psiTracker) patSection(section []byte) (changed bool) {
	if section[0] != tableIDPAT {
		return
	}
	entries, version, err := ParsePAT(section)
	if err != nil {
		return
	}
	if int(version) != p.patVersion {
		p.patVersion = int(version)
		clear(p.patSections)
	}
	p.patSections[section[6]] = entries
	var merged []PATEntry
	for _, number := range slices.Sorted(maps.Keys(p.patSections)) {
		merged = append(merged, p.patSections[number]...)
	}
	if slices.Equal(merged, p.pat) {
		return
	}
	p.pat = merged
	for number, program := range p.programs {
		if !slices.Contains(merged, PATEntry{Number: number, PMTPID: program.PMTPID}) {
			delete(p.programs, number)
			delete(p.raw, number)
		}
	}
	for pid := range p.assemblers {
		if pid != PIDPAT && !slices.ContainsFunc(merged, func(e PATEntry) bool { return e.PMTPID == pid }) {
			delete(p.assemblers, pid)
		}
	}
	for _, entry := range merged {
		if p.assemblers[entry.PMTPID] == nil {
			p.assemblers[entry.PMTPID] = &sectionAssembler{}
		}
	}
	changed = true
	return
}
