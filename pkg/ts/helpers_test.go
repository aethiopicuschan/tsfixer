package ts_test

import (
	"bytes"
	"io"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

const (
	pmtPID   uint16 = 0x1F0
	pcrPID   uint16 = 0x1FF
	videoPID uint16 = 0x100
	audioPID uint16 = 0x110
	dataPID  uint16 = 0x130
)

// streamOptions selects the shape of a synthetic stream.
type streamOptions struct {
	// frames is the number of video and audio PES packets.
	frames int
	// videoSize is the payload size of a video PES packet (default 3000).
	videoSize int
	// pcrOnVideo carries the PCR on the video PID instead of its own PID.
	pcrOnVideo bool
	// secondProgram adds a second program with its own video and audio.
	secondProgram bool
	// versionChange re-announces the PMT with a new version in the middle.
	versionChange bool
	// interleave mixes the audio packets into the video packets of a frame.
	interleave bool
}

// pattern returns n deterministic bytes that differ from packet to packet.
func pattern(seed int, n int) []byte {
	out := make([]byte, n)
	state := uint32(seed)*2654435761 + 12345
	for i := range out {
		state = state*1664525 + 1013904223
		out[i] = byte(state >> 24)
	}
	return out
}

// videoPES returns the i-th video PES packet of a synthetic stream.
func videoPES(i int, size int) ts.PES {
	return ts.PES{
		Header: ts.PESHeader{
			StreamID:      0xE0,
			PTS:           ts.Timestamp(90000 + 3003*(i+1)),
			DTS:           ts.Timestamp(90000 + 3003*i),
			Unbounded:     true,
			DataAlignment: true,
		},
		Payload:      pattern(i, size),
		RandomAccess: i%5 == 0,
	}
}

// audioPES returns the i-th audio PES packet of a synthetic stream.
func audioPES(i int) ts.PES {
	return ts.PES{
		Header:  ts.PESHeader{StreamID: 0xC0, PTS: ts.Timestamp(90000 + 1920*i), DTS: ts.NoTimestamp},
		Payload: pattern(1000+i, 600),
	}
}

// buildStream builds a synthetic stream with one video and one audio stream.
func buildStream(o streamOptions) []byte {
	if o.videoSize == 0 {
		o.videoSize = 3000
	}
	program := ts.Program{
		Number: 1,
		PMTPID: pmtPID,
		PCRPID: pcrPID,
		Streams: []ts.Stream{
			{PID: videoPID, Type: ts.StreamTypeMPEG2Video},
			{PID: audioPID, Type: ts.StreamTypeAACADTS},
			{PID: dataPID, Type: ts.StreamTypePrivatePES},
		},
	}
	if o.pcrOnVideo {
		program.PCRPID = videoPID
	}
	b := tstest.NewBuilder().AddProgram(program)
	if o.secondProgram {
		b.AddProgram(ts.Program{
			Number: 2,
			PMTPID: pmtPID + 1,
			PCRPID: pcrPID,
			Streams: []ts.Stream{
				{PID: videoPID + 1, Type: ts.StreamTypeMPEG2Video},
				{PID: audioPID + 1, Type: ts.StreamTypeAACADTS},
				{PID: audioPID + 2, Type: ts.StreamTypeAACADTS},
			},
		})
	}
	var videoCC, audioCC uint8
	for i := range o.frames {
		if i%4 == 0 {
			if o.versionChange && i == o.frames/2/4*4 {
				program.Version++
				program.Streams = program.Streams[:2]
				b.AddProgram(program)
			}
			b.PSI()
		}
		pcr := ts.PCR(27000000 + 900900*i)
		var pcrs map[int]ts.PCR
		if o.pcrOnVideo {
			// One PCR at the PES start and one in the middle of the PES packet.
			pcrs = map[int]ts.PCR{0: pcr, 3: pcr + 1000}
		} else {
			b.PCR(pcrPID, pcr)
		}
		video := tstest.Packetize(videoPID, videoPES(i, o.videoSize), &videoCC, pcrs)
		audio := tstest.Packetize(audioPID, audioPES(i), &audioCC, nil)
		if o.interleave {
			for _, packet := range tstest.Split(tstest.Interleave(video, audio)) {
				b.Raw(packet)
			}
		} else {
			for _, packet := range append(video, audio...) {
				b.Raw(packet)
			}
		}
		b.PES(dataPID, ts.PES{Header: ts.PESHeader{StreamID: 0xBF}, Payload: pattern(2000+i, 40)})
		if o.secondProgram {
			b.PES(videoPID+1, videoPES(100+i, 900))
			b.PES(audioPID+1, audioPES(100+i))
			b.PES(audioPID+2, audioPES(200+i))
		}
		b.Null(1)
	}
	return b.Bytes()
}

// handler is a ts.Handler made of two functions.
type handler struct {
	unit  func(u *ts.Unit, e *ts.Emitter) error
	flush func(e *ts.Emitter, reason ts.FlushReason) error
}

func (h handler) Unit(u *ts.Unit, e *ts.Emitter) error {
	if h.unit == nil {
		return nil
	}
	return h.unit(u, e)
}

func (h handler) Flush(e *ts.Emitter, reason ts.FlushReason) error {
	if h.flush == nil {
		return nil
	}
	return h.flush(e, reason)
}

// selectPID returns a Select function that attaches h to a single PID.
func selectPID(pid uint16, h ts.Handler) func(ts.Program, ts.Stream) ts.Handler {
	return func(program ts.Program, stream ts.Stream) ts.Handler {
		if stream.PID != pid {
			return nil
		}
		return h
	}
}

// selectMedia returns a Select function that attaches a new KeepAll handler
// to every video and audio stream.
func selectMedia() func(ts.Program, ts.Stream) ts.Handler {
	return func(program ts.Program, stream ts.Stream) ts.Handler {
		if stream.Type != ts.StreamTypeMPEG2Video && stream.Type != ts.StreamTypeAACADTS {
			return nil
		}
		return &tstest.KeepAll{}
	}
}

// transform runs data through a Transformer and returns the whole output.
func transform(data []byte, config ts.Config) ([]byte, error) {
	return io.ReadAll(ts.NewTransformer(bytes.NewReader(data), config))
}

// samePES returns a PES that reproduces u exactly, also when u is a piece of
// a PES packet that was split.
func samePES(u *ts.Unit) ts.PES {
	return ts.PES{Header: u.Header, RawHeader: u.RawHeader, Payload: u.Payload, RandomAccess: u.RandomAccess, Continuation: u.Continuation}
}

// pcrValues returns every PCR carried on pid, in order. Packets with a
// transport error are skipped: nothing in them can be trusted, so their slot
// may be reused when the unit around them is replaced.
func pcrValues(data []byte, pid uint16) []ts.PCR {
	var out []ts.PCR
	for _, packet := range tstest.Split(data) {
		if header := ts.ParsePacket(packet); header.PID == pid && header.HasPCR && !header.TEI {
			out = append(out, header.PCR)
		}
	}
	return out
}
