package audio_test

import (
	"bytes"
	"fmt"
	"io"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/audio"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

// dropped returns a damage function that removes the packets indices selects
// and marks the frames they carried as lost.
func dropped(indices func(s stream) []int) func(s stream) ([]byte, []bool) {
	return func(s stream) ([]byte, []bool) {
		list := indices(s)
		return tstest.Drop(s.data, list...), s.lost(list...)
	}
}

// rewound returns the stream of s with the packets from the first packet of
// audio PES packet from up to the last packet of audio PES packet to written
// twice, as recorders do around a drop.
func rewound(s stream, from int, to int) (data []byte) {
	start, end := s.pes[from][0]*ts.PacketSize, (s.pes[to][1]+1)*ts.PacketSize
	data = append([]byte{}, s.data[:end]...)
	data = append(data, s.data[start:end]...)
	data = append(data, s.data[end:]...)
	return
}

// frameOf returns a layout.frame function for frames with the given
// constant header bits and first raw data block byte.
func frameOf(fixed uint32, first byte) func(i int) []byte {
	return func(i int) []byte {
		return testFrame(fixed, first, i, 300+i*53%150)
	}
}

func TestConceal(t *testing.T) {
	t.Parallel()

	aligned := layout{frames: 12}
	straddling := layout{frames: 16, pesSize: 720, lead: 100}

	testcases := []struct {
		name   string
		layout layout
		// damage returns the damaged stream and the frames that are lost
		// (nil if none is); without it the stream stays undamaged.
		damage func(s stream) ([]byte, []bool)
		// expect overrides the frames of stream.concealed.
		expect func(t *testing.T, s stream, repeat bool) []want
		// identical tells that the output must equal the input.
		identical bool
		// wantLosses is the number of continuity errors left on the audio PID.
		wantLosses int
	}{
		{name: "undamaged", layout: aligned, identical: true},
		{name: "undamaged, frames straddle PES packets", layout: straddling, identical: true},
		{name: "undamaged, ends in the middle of a frame", layout: layout{frames: 16, pesSize: 720, lead: 100, cut: 150}, identical: true},
		{name: "undamaged, second audio stream", layout: layout{frames: 12, second: true}, identical: true},
		{
			name:   "undamaged, PTS jumps back",
			layout: layout{frames: 12, pts: func(i int) ts.Timestamp { return ts.Timestamp(testBasePTS + 1920*i - 500000*(i/6)) }},
			// A change of the time base is no damage.
			identical: true,
		},
		{
			name:      "undamaged, PTS jumps ahead",
			layout:    layout{frames: 12, pts: func(i int) ts.Timestamp { return ts.Timestamp(testBasePTS + 1920*i + 5760*(i/6)) }},
			identical: true,
		},
		{
			name: "undamaged, PTS and PCR jump ahead together",
			layout: layout{
				frames: 24,
				pts:    func(i int) ts.Timestamp { return ts.Timestamp(testBasePTS + 1920*i + 180000*(i/12)) },
				clock:  func(i int) ts.PCR { return ts.PCR(27000000 + 576000*i + 300*180000*(i/12)) },
			},
			// A stream that was cut and joined looks like this. Nothing is
			// lost, so nothing is generated.
			identical: true,
		},
		{
			name: "undamaged, PTS and PCR jump ahead together, two frames per PES packet",
			layout: layout{
				frames: 24,
				perPES: 2,
				pts:    func(i int) ts.Timestamp { return ts.Timestamp(testBasePTS + 1920*i + 180000*(i/12)) },
				clock:  func(i int) ts.PCR { return ts.PCR(27000000 + 2*576000*i + 300*180000*(i/6)) },
			},
			identical: true,
		},
		{
			name: "undamaged, PTS and PCR jump ahead together, frames straddle PES packets",
			layout: layout{
				frames:  40,
				frame:   func(i int) []byte { return testFrame(testStereo, testPair, i, 360) },
				pesSize: 720,
				pts:     func(i int) ts.Timestamp { return ts.Timestamp(testBasePTS + 1920*i + 180000*(i/20)) },
				clock:   func(i int) ts.PCR { return ts.PCR(27000000 + 2*576000*i + 300*180000*(i/10)) },
			},
			identical: true,
		},
		{
			name:      "undamaged, two frames per PES packet",
			layout:    layout{frames: 24, perPES: 2},
			identical: true,
		},
		{
			name:      "undamaged, time stamps wrap",
			layout:    layout{frames: 12, pts: func(i int) ts.Timestamp { return ts.Timestamp(1<<33 - 1920*6).Add(int64(1920 * i)) }},
			identical: true,
		},
		{
			name:      "not ADTS",
			layout:    layout{frames: 12, frame: func(i int) []byte { return bytes.Repeat([]byte{byte(i), 0x55}, 180) }},
			damage:    dropped(func(s stream) []int { return []int{s.pes[5][0] + 1} }),
			identical: true,
		},
		{
			name:   "several raw data blocks per frame are not understood",
			layout: layout{frames: 12, frame: func(i int) []byte { f := frameOf(testStereo, testPair)(i); f[6] |= 1; return f }},
			damage: dropped(func(s stream) []int { return []int{s.pes[5][0] + 1} }),
			// The stream is never modified.
			identical: true,
		},
		{
			name:   "middle of a frame lost",
			layout: aligned,
			damage: dropped(func(s stream) []int { return []int{s.pes[5][0] + 1} }),
		},
		{
			name:   "start of a frame lost with the PES header",
			layout: aligned,
			damage: dropped(func(s stream) []int { return []int{s.pes[5][0]} }),
		},
		{
			name:   "end of a frame lost",
			layout: aligned,
			damage: dropped(func(s stream) []int { return []int{s.pes[5][1]} }),
		},
		{
			name:   "whole PES packet lost",
			layout: aligned,
			damage: dropped(func(s stream) []int { return s.packetsOf(5) }),
		},
		{
			name:   "three PES packets lost",
			layout: aligned,
			damage: dropped(func(s stream) []int { return s.packetsOf(4, 5, 6) }),
		},
		{
			name:   "end of a frame and start of the next lost",
			layout: aligned,
			damage: dropped(func(s stream) []int { return []int{s.pes[4][1], s.pes[5][0]} }),
		},
		{
			name:   "two separate single frames lost",
			layout: aligned,
			damage: dropped(func(s stream) []int { return []int{s.pes[3][0] + 1, s.pes[8][0] + 1} }),
		},
		{
			name:   "every other frame lost",
			layout: aligned,
			damage: dropped(func(s stream) []int { return []int{s.pes[3][0] + 1, s.pes[5][0] + 1, s.pes[7][0] + 1} }),
		},
		{
			name:   "scrambled packet",
			layout: aligned,
			damage: func(s stream) ([]byte, []bool) {
				return tstest.Scramble(s.data, s.pes[5][0]+1), s.lost(s.pes[5][0] + 1)
			},
		},
		{
			name:   "packet with transport error",
			layout: aligned,
			damage: func(s stream) ([]byte, []bool) {
				return tstest.SetTEI(s.data, s.pes[5][0]+1), s.lost(s.pes[5][0] + 1)
			},
		},
		{
			name:   "frame length corrupted without a loss",
			layout: aligned,
			damage: func(s stream) ([]byte, []bool) {
				// Byte 4 of the ADTS header, behind the 4 byte packet header
				// and the 14 byte PES header.
				return tstest.Corrupt(s.data, s.pes[5][0], 4+14+4, 1), s.lost(s.pes[5][0])
			},
		},
		{
			name:   "frame header corrupted without a loss",
			layout: aligned,
			damage: func(s stream) ([]byte, []bool) {
				// Byte 2 of the ADTS header: profile and sampling frequency.
				return tstest.Corrupt(s.data, s.pes[5][0], 4+14+2, 1), s.lost(s.pes[5][0])
			},
		},
		{
			name: "private, original and home bits vary",
			layout: layout{frames: 12, frame: func(i int) []byte {
				// These bits say nothing about how the stream is coded.
				return frameOf(testStereo|uint32(i%2)<<5|uint32(i%3&1)<<1|uint32(i%5&1), testPair)(i)
			}},
			damage: dropped(func(s stream) []int { return s.packetsOf(5) }),
		},
		{
			name:   "damage in front of the first frame",
			layout: aligned,
			damage: dropped(func(s stream) []int { return []int{s.pes[0][0] + 1} }),
			// Nothing is known about the stream yet, so it is left alone.
			identical: true,
		},
		{
			name:   "last frame damaged",
			layout: aligned,
			damage: dropped(func(s stream) []int { return []int{s.pes[11][0] + 1} }),
			// Its PES header tells that a frame belongs here, so it is
			// replaced by silence, also by repeat: no frame follows.
		},
		{
			name:   "last frame lost with its PES header",
			layout: aligned,
			damage: dropped(func(s stream) []int { return []int{s.pes[11][0]} }),
			// Nothing tells that a frame is missing.
			expect: func(t *testing.T, s stream, repeat bool) []want {
				return s.concealed(t, make([]bool, 12), repeat)[:11]
			},
		},
		{
			name:   "frame in front of the last one lost",
			layout: aligned,
			// The last frame has no frame behind it that confirms it, but
			// it stands where its PES packet says.
			damage: dropped(func(s stream) []int { return s.packetsOf(10) }),
		},
		{
			name:   "frames lost in front of a last frame that the end of the stream cuts",
			layout: aligned,
			damage: func(s stream) ([]byte, []bool) {
				// Without its last packet the last PES packet is as long as
				// the recording got; that is no damage.
				return tstest.Drop(s.data, append(s.packetsOf(10), s.pes[9][0]+1, s.pes[11][1])...), nil
			},
			// The timeline is filled up to the PES packet the stream ends
			// in, which is kept as it is.
			expect: func(t *testing.T, s stream, repeat bool) []want {
				lost := s.lost(append(s.packetsOf(10), s.pes[9][0]+1)...)
				return s.concealed(t, lost, false)[:11]
			},
		},
		{
			name: "straddling, loss in the last PES packet",
			layout: layout{frames: 200, pesSize: 720, lead: 20, frame: func(i int) []byte {
				return testFrame(testStereo, testPair, i, 60+i%5*4)
			}},
			damage: dropped(func(s stream) []int { return []int{s.pes[len(s.pes)-1][0] + 1} }),
			// The frames behind the loss are intact, but no PES packet
			// follows that places them on the timeline, and nothing tells
			// how many frames are missing in front of them: the stream ends
			// with the last frame whose place is known.
			expect: func(t *testing.T, s stream, repeat bool) []want {
				lost := s.lost(s.pes[len(s.pes)-1][0] + 1)
				frames := s.concealed(t, make([]bool, len(s.frames)), false)
				// concealed leaves out the first frame, whose start is cut off.
				return frames[:slices.Index(lost, true)-1]
			},
		},
		{
			name:   "stretch of the stream written twice",
			layout: aligned,
			damage: func(s stream) ([]byte, []bool) {
				return rewound(s, 4, 5), make([]bool, 12)
			},
		},
		{
			name:   "damaged frame written again intact",
			layout: aligned,
			damage: func(s stream) ([]byte, []bool) {
				return tstest.Drop(rewound(s, 4, 5), s.pes[5][0]+1), make([]bool, 12)
			},
		},
		{
			name:   "duplicate packet next to a loss",
			layout: aligned,
			damage: func(s stream) ([]byte, []bool) {
				data := tstest.Duplicate(s.data, s.pes[6][0]+1)
				return tstest.Drop(data, s.pes[5][0]+1), s.lost(s.pes[5][0] + 1)
			},
		},
		{
			name:   "duplicate packet far from any loss",
			layout: aligned,
			damage: func(s stream) ([]byte, []bool) {
				return tstest.Duplicate(s.data, s.pes[6][0]+1), make([]bool, 12)
			},
			// A duplicate packet is legal.
			identical: true,
		},
		{
			name: "hole longer than the limit",
			layout: layout{frames: 12, pts: func(i int) ts.Timestamp {
				return ts.Timestamp(testBasePTS + 1920*i + (audio.MaxFillTicks+1920)*(i/6))
			}},
			damage: dropped(func(s stream) []int { return s.packetsOf(5) }),
			// The hole is not filled and stays visible in the counter.
			expect: func(t *testing.T, s stream, repeat bool) []want {
				frames := s.concealed(t, make([]bool, 12), repeat)
				return append(frames[:5:5], frames[6:]...)
			},
			wantLosses: 1,
		},
		{
			name: "hole as long as the limit",
			layout: layout{frames: 6, pts: func(i int) ts.Timestamp {
				return ts.Timestamp(testBasePTS + 1920*i + (audio.MaxFillTicks/1920*1920-1920)*(i/3))
			}},
			damage: dropped(func(s stream) []int { return s.packetsOf(2) }),
			expect: func(t *testing.T, s stream, repeat bool) []want {
				frames := []want{{s.frames[0], s.pts[0]}, {s.frames[1], s.pts[1]}}
				for i := range audio.MaxFillTicks / 1920 {
					frames = append(frames, want{testSilent(t, s.frames[3]), s.pts[1].Add(int64(1920 * (i + 1)))})
				}
				return append(frames, want{s.frames[3], s.pts[3]}, want{s.frames[4], s.pts[4]}, want{s.frames[5], s.pts[5]})
			},
		},
		{
			name: "time stamps resume off the grid",
			layout: layout{frames: 12, pts: func(i int) ts.Timestamp {
				return ts.Timestamp(testBasePTS + 1920*i + 1000*(i/6))
			}},
			damage: dropped(func(s stream) []int { return s.packetsOf(5) }),
			// The missing frame is generated on the grid of the frames in
			// front of the hole.
			expect: func(t *testing.T, s stream, repeat bool) []want {
				frames := s.concealed(t, s.lost(s.packetsOf(5)...), repeat)
				frames[5].pts = s.pts[4].Add(1920)
				return frames
			},
		},
		{
			name: "time stamps resume far behind",
			layout: layout{frames: 12, pts: func(i int) ts.Timestamp {
				return ts.Timestamp(testBasePTS + 1920*i + 2*audio.MaxFillTicks*(1-i/6))
			}},
			damage: dropped(func(s stream) []int { return s.packetsOf(5) }),
			// A new time base: nothing can be said about the hole.
			expect: func(t *testing.T, s stream, repeat bool) []want {
				frames := s.concealed(t, make([]bool, 12), repeat)
				return append(frames[:5:5], frames[6:]...)
			},
		},
		{
			name: "time stamps jump ahead at a loss",
			layout: layout{frames: 12, pts: func(i int) ts.Timestamp {
				return ts.Timestamp(testBasePTS + 1920*i + 5760*(i/6))
			}},
			damage: dropped(func(s stream) []int { return s.packetsOf(5) }),
			// Three more frames than the lost one are missing on the timeline.
			expect: func(t *testing.T, s stream, repeat bool) []want {
				frames := s.concealed(t, make([]bool, 12), repeat)
				silent := testSilent(t, s.frames[6])
				filled := append([]want{}, frames[:5]...)
				for i := range 4 {
					filled = append(filled, want{silent, s.pts[4].Add(int64(1920 * (i + 1)))})
				}
				return append(filled, frames[6:]...)
			},
		},
		{
			name: "time stamps jump ahead at a loss with a discontinuity",
			layout: layout{frames: 12, pts: func(i int) ts.Timestamp {
				return ts.Timestamp(testBasePTS + 1920*i + 5760*(i/6))
			}},
			damage: func(s stream) ([]byte, []bool) {
				// The PCR packet in front of the sixth PES packet announces
				// the new time base with discontinuity_indicator.
				data := tstest.Drop(s.data, s.packetsOf(5)...)
				index := tstest.PacketsOf(data, testPCRPID)[6]
				data[index*ts.PacketSize+5] |= 0x80
				return data, nil
			},
			// Time stamps are not comparable across a discontinuity.
			expect: func(t *testing.T, s stream, repeat bool) []want {
				frames := s.concealed(t, make([]bool, 12), repeat)
				return append(frames[:5:5], frames[6:]...)
			},
		},
		{
			name:   "PES header corrupted",
			layout: aligned,
			damage: func(s stream) ([]byte, []bool) {
				// The start code prefix of the PES packet.
				return tstest.Corrupt(s.data, s.pes[5][0], 4, 3), s.lost(s.pes[5][0])
			},
		},
		{
			name:   "PES header corrupted and packet lost",
			layout: aligned,
			damage: func(s stream) ([]byte, []bool) {
				data := tstest.Corrupt(s.data, s.pes[5][0], 4, 3)
				return tstest.Drop(data, s.pes[5][0]+1), s.lost(s.pes[5][0])
			},
		},
		{
			name: "frame between two losses",
			layout: layout{frames: 200, pesSize: 720, lead: 30, frame: func(i int) []byte {
				return testFrame(testStereo, testPair, i, 60+i%5*4)
			}},
			damage: func(s stream) ([]byte, []bool) {
				// The frames that arrive between the two losses are intact,
				// but nothing tells where on the timeline they belong.
				first := s.pes[4][0]
				return tstest.Drop(s.data, first+1, first+3), s.lost(first+1, first+2, first+3)
			},
		},
		{
			name:   "stream stalls in the middle of a PES packet",
			layout: aligned,
			damage: func(s stream) ([]byte, []bool) {
				// The transformer cuts the PES packet it waits for; nothing
				// is damaged by that.
				at := (s.pes[6][0] + 1) * ts.PacketSize
				data := append([]byte{}, s.data[:at]...)
				data = append(data, bytes.Repeat(ts.NullPacket(), ts.DefaultMaxIdlePackets+10)...)
				return append(data, s.data[at:]...), nil
			},
			identical: true,
		},
		{
			name:      "no time stamps",
			layout:    layout{frames: 1500, pts: func(i int) ts.Timestamp { return ts.NoTimestamp }},
			identical: true,
		},
		{
			name:   "sixteen packets lost with a loss on another PID",
			layout: layout{frames: 24, frame: func(i int) []byte { return testFrame(testStereo, testPair, i, 340) }},
			damage: func(s stream) ([]byte, []bool) {
				// Every PES packet takes two transport packets, so the
				// counter of the audio PID does not show the loss.
				indices := append(s.packetsOf(6, 7, 8, 9, 10, 11, 12, 13), s.pes[8][0]-1)
				lost := s.lost(indices...)
				// The frame in front of the loss cannot be trusted: if it
				// were cut, the bytes of a later frame could complete it.
				lost[5] = true
				return tstest.Drop(s.data, indices...), lost
			},
		},
		{
			name:   "sixteen packets lost, seen only by the clock",
			layout: layout{frames: 24, frame: func(i int) []byte { return testFrame(testStereo, testPair, i, 340) }},
			// No continuity counter shows the loss; only the PCR went ahead
			// together with the PTS. A stream whose time base changes looks
			// just the same, so that is no proof of a loss.
			damage: func(s stream) ([]byte, []bool) {
				return tstest.Drop(s.data, s.packetsOf(6, 7, 8, 9, 10, 11, 12, 13)...), nil
			},
			identical: true,
		},
		{
			name:   "sixteen packets lost from the end of a PES packet on",
			layout: layout{frames: 48, perPES: 2, frame: func(i int) []byte { return testFrame(testStereo, testPair, i, 400+i%4/2*5) }},
			damage: func(s stream) ([]byte, []bool) {
				// Every PES packet takes five transport packets: the last
				// one of a PES packet and the three PES packets behind it
				// are lost. The counter shows nothing; the unit is too
				// short and the next one is intact.
				indices := append(s.packetsOf(11, 12, 13), s.pes[10][1])
				lost := s.lost(indices...)
				// Nothing of the short unit is trusted.
				lost[20] = true
				return tstest.Drop(s.data, indices...), lost
			},
		},
		{
			name:   "sixteen packets lost in front of the last PES packet",
			layout: layout{frames: 30, perPES: 2, frame: func(i int) []byte { return testFrame(testStereo, testPair, i, 400+i%4/2*5) }},
			damage: func(s stream) ([]byte, []bool) {
				// The intact PES packet behind the loss is the last one: its
				// frames must not be chained to the short unit and it must
				// keep its PTS.
				indices := append(s.packetsOf(11, 12, 13), s.pes[10][1])
				lost := s.lost(indices...)
				lost[20] = true
				return tstest.Drop(s.data, indices...), lost
			},
		},
		{
			name:   "sixteen packets lost without any trace",
			layout: layout{frames: 24, frame: func(i int) []byte { return testFrame(testStereo, testPair, i, 340) }},
			damage: func(s stream) ([]byte, []bool) {
				// The PCR packets of the lost stretch are gone as well and
				// those behind it go on as if nothing happened, as they
				// would if the broadcaster had left out the frames.
				data := append([]byte{}, s.data...)
				clock := tstest.PacketsOf(data, testPCRPID)
				for i := 14; i < len(clock); i++ {
					copy(data[clock[i]*ts.PacketSize:][:ts.PacketSize], s.data[clock[i-8]*ts.PacketSize:][:ts.PacketSize])
				}
				indices := s.packetsOf(6, 7, 8, 9, 10, 11, 12, 13)
				return tstest.Drop(data, append(indices, clock[6:14]...)...), nil
			},
			// A jump of the time stamps alone is a change of the time base.
			identical: true,
		},
		{
			name:   "straddling, middle of a PES packet lost",
			layout: straddling,
			damage: dropped(func(s stream) []int { return []int{s.pes[3][0] + 1} }),
		},
		{
			name:   "straddling, start of a PES packet lost",
			layout: straddling,
			damage: dropped(func(s stream) []int { return []int{s.pes[3][0]} }),
		},
		{
			name:   "straddling, end of a PES packet lost",
			layout: straddling,
			damage: dropped(func(s stream) []int { return []int{s.pes[3][1]} }),
		},
		{
			name:   "straddling, whole PES packet lost",
			layout: straddling,
			damage: dropped(func(s stream) []int { return s.packetsOf(3) }),
		},
		{
			name:   "straddling, two PES packets lost",
			layout: straddling,
			damage: dropped(func(s stream) []int { return s.packetsOf(3, 4) }),
		},
		{
			name:   "straddling, end of a PES packet and start of the next lost",
			layout: straddling,
			damage: dropped(func(s stream) []int { return []int{s.pes[3][1], s.pes[4][0]} }),
		},
		{
			name:   "straddling, two separate losses",
			layout: layout{frames: 30, pesSize: 720, lead: 100},
			damage: dropped(func(s stream) []int { return []int{s.pes[3][0] + 1, s.pes[9][0] + 2} }),
		},
		{
			name:   "straddling, stretch of the stream written twice",
			layout: straddling,
			damage: func(s stream) ([]byte, []bool) {
				return rewound(s, 3, 4), make([]bool, 16)
			},
		},
		{
			name:   "large frames in small PES packets",
			layout: layout{frames: 12, frame: func(i int) []byte { return testFrame(testStereo, testPair, i, 1500+i*53%150) }, pesSize: 720, lead: 100},
			damage: dropped(func(s stream) []int { return []int{s.pes[9][0] + 1} }),
		},
		{
			name:   "mono",
			layout: layout{frames: 12, frame: frameOf(testFixed(0, 3, 1), 0x06)},
			damage: dropped(func(s stream) []int { return s.packetsOf(4, 5) }),
		},
		{
			name:   "dual mono",
			layout: layout{frames: 12, frame: frameOf(testFixed(0, 3, 0), 0x00)},
			damage: dropped(func(s stream) []int { return s.packetsOf(4, 5) }),
		},
		{
			name:   "5.1",
			layout: layout{frames: 12, frame: frameOf(testFixed(0, 3, 6), 0x00)},
			damage: dropped(func(s stream) []int { return s.packetsOf(4, 5) }),
		},
		{
			name:   "without CRC",
			layout: layout{frames: 12, frame: frameOf(testFixed(1, 3, 2), testPair)},
			damage: dropped(func(s stream) []int { return s.packetsOf(4, 5) }),
		},
		{
			name: "32 kHz",
			layout: layout{
				frames: 12,
				frame:  frameOf(testFixed(0, 5, 2), testPair),
				pts:    func(i int) ts.Timestamp { return ts.Timestamp(testBasePTS + 2880*i) },
			},
			damage: dropped(func(s stream) []int { return s.packetsOf(4, 5) }),
		},
		{
			name: "44.1 kHz",
			layout: layout{
				frames: 12,
				frame:  frameOf(testFixed(0, 4, 2), testPair),
				// A frame lasts 2089.8 ticks; the time stamps are truncated.
				pts: func(i int) ts.Timestamp { return ts.Timestamp(testBasePTS + 1024*90000*i/44100) },
			},
			damage: dropped(func(s stream) []int { return s.packetsOf(4, 5) }),
			expect: func(t *testing.T, s stream, repeat bool) []want {
				frames := s.concealed(t, s.lost(s.packetsOf(4, 5)...), repeat)
				// Generated frames are placed by rounding from the frame in
				// front of the hole.
				frames[4].pts = s.pts[3].Add(2090)
				frames[5].pts = s.pts[3].Add(4180)
				return frames
			},
		},
		{
			name: "configuration changes in the hole",
			layout: layout{frames: 12, frame: func(i int) []byte {
				if i < 5 {
					return frameOf(testStereo, testPair)(i)
				}
				return frameOf(testFixed(0, 3, 1), 0x00)(i)
			}},
			damage: dropped(func(s stream) []int { return s.packetsOf(4, 5) }),
		},
		{
			name:   "configuration changes without damage",
			layout: layout{frames: 12, frame: func(i int) []byte { return frameOf(testFixed(0, 3, uint32(1+i/6)), 0x00)(i) }},
			damage: dropped(func(s stream) []int { return s.packetsOf(9) }),
		},
		{
			name:   "unknown channel layout",
			layout: layout{frames: 12, frame: frameOf(testFixed(0, 3, 0), testPair)},
			damage: dropped(func(s stream) []int { return s.packetsOf(4, 5) }),
			// No frame can be generated, so the stream is left alone.
			identical: true,
		},
		{
			name:   "second audio stream",
			layout: layout{frames: 12, second: true},
			damage: dropped(func(s stream) []int { return s.packetsOf(5) }),
		},
	}

	fixers := []types.Fixer{audio.NewSilence(), audio.NewRepeat(), audio.NewFade(), audio.NewAuto()}

	for _, tc := range testcases {
		for _, fixer := range fixers {
			t.Run(tc.name+"/"+fixer.Name(), func(t *testing.T) {
				t.Parallel()

				s := tc.layout.build()
				input, lost := s.data, make([]bool, len(s.frames))
				if tc.damage != nil {
					if input, lost = tc.damage(s); lost == nil {
						lost = make([]bool, len(s.frames))
					}
				}
				out := fix(t, fixer, input)

				assert.Zero(t, len(out)%ts.PacketSize)
				// Everything but the audio stream is untouched.
				assert.True(t, bytes.Equal(tstest.WithoutPID(input, testAudioPID), tstest.WithoutPID(out, testAudioPID)), "other PIDs changed")
				if tc.identical {
					assert.True(t, bytes.Equal(input, out), "output differs from input")
					return
				}
				repeat := repeats(fixer)
				expected := s.concealed(t, lost, repeat)
				if tc.expect != nil {
					expected = tc.expect(t, s, repeat)
				}
				skip := 0
				if tc.layout.lead > 0 {
					skip = s.offsets[1]
				}
				assertFrames(t, expected, out, testAudioPID, skip, tc.wantLosses > 0)
				assert.Equal(t, tc.wantLosses, lossesOf(out, testAudioPID))
				assert.Zero(t, duplicatesOf(out, testAudioPID))
			})
		}
	}
}

func TestConceal_InvisibleLoss(t *testing.T) {
	t.Parallel()

	// Frames of a constant size in PES packets that are cut regardless of
	// them: when eight PES packets (32 transport packets, 15 frames) vanish,
	// neither the continuity counter nor the chain of the frames shows it.
	// Only a packet lost on another PID at that time hints at it, and the
	// PTS of the PES packet behind the loss tells how much is missing. The
	// frame that the loss cut is completed by the bytes of the frame 15
	// slots later; it must not survive, and no frame may land in a slot
	// that is not its own.
	testcases := []struct {
		name string
		lead int
	}{
		{name: "PES packets start with a frame now and then", lead: 0},
		{name: "frame starts right behind the PES packet start", lead: 382},
		{name: "frame starts in the middle of the PES packet", lead: 334},
		{name: "frame starts at the end of the PES packet", lead: 4},
	}

	for _, tc := range testcases {
		s := layout{frames: 120, pesSize: 720, lead: tc.lead, frame: func(i int) []byte {
			return testFrame(testStereo, testPair, i, 384)
		}}.build()
		first := 0
		for s.offsets[first] < 0 {
			first++
		}
		silent := testSilent(t, s.frames[0])
		for lost := 20; lost < 28; lost++ {
			for _, fixer := range []types.Fixer{audio.NewSilence(), audio.NewRepeat(), audio.NewFade(), audio.NewAuto()} {
				t.Run(fmt.Sprintf("%s/%d/%s", tc.name, lost, fixer.Name()), func(t *testing.T) {
					t.Parallel()

					indices := s.packetsOf(lost, lost+1, lost+2, lost+3, lost+4, lost+5, lost+6, lost+7)
					// The last packet of the stand-in for the video in front
					// of an audio PES packet in the lost stretch.
					input := tstest.Drop(s.data, append(indices, s.pes[lost+3][0]-1)...)
					if !assert.Zero(t, lossesOf(input, testAudioPID), "the loss shows in the counter") {
						return
					}
					out := fix(t, fixer, input)

					frames := framesOf(t, out, testAudioPID, max(s.offsets[first], 0), false)
					if !assert.Len(t, frames, len(s.frames)-first) {
						return
					}
					generated := 0
					for i, frame := range frames {
						if frame.pts.Valid() {
							assert.Equal(t, s.pts[first+i], frame.pts, "PTS of frame %d", first+i)
						}
						if bytes.Equal(frame.data, silent) {
							generated++
							continue
						}
						assert.True(t, bytes.Equal(frame.data, s.frames[first+i]), "frame %d is neither the original nor silent", first+i)
					}
					// The 15 lost frames and at most the two the loss cut
					// or that are distrusted in front of it.
					assert.GreaterOrEqual(t, generated, 15)
					assert.LessOrEqual(t, generated, 17)
					assert.Zero(t, lossesOf(out, testAudioPID))
				})
			}
		}
	}
}

func TestConceal_CRC(t *testing.T) {
	t.Parallel()

	// protected has frames with a correct CRC, unprotected frames whose CRC
	// never fits, as in a stream whose layout is not understood.
	protected := layout{frames: 80, frame: func(i int) []byte { return testProtected(i, 300+i*53%150, 600+i*7) }}
	unprotected := layout{frames: 80}
	// altered returns the stream with a byte of frame 60 that the CRC
	// protects altered, behind the 4 byte packet header, the 14 byte PES
	// header and the 9 byte frame header.
	altered := func(s stream) (data []byte) {
		data = tstest.Corrupt(s.data, s.pes[60][0], 4+14+9+3, 1)
		return
	}
	// hinted returns data without the last packet of the stand-in for the
	// video in front of frame 60, a loss on another PID.
	hinted := func(s stream, data []byte) (out []byte) {
		out = tstest.Drop(data, s.pes[60][0]-1)
		return
	}

	testcases := []struct {
		name   string
		layout layout
		damage func(s stream) []byte
		// lost is the frame that has to be concealed, or -1 if the output
		// must equal the input.
		lost int
	}{
		{name: "altered frame next to a loss on another PID", layout: protected, damage: func(s stream) []byte { return hinted(s, altered(s)) }, lost: 60},
		// Without a loss anywhere nothing is ever changed.
		{name: "altered frame without any loss", layout: protected, damage: altered, lost: -1},
		{name: "loss on another PID alone", layout: protected, damage: func(s stream) []byte { return hinted(s, s.data) }, lost: -1},
		// A stream whose CRC never fitted is not judged by it.
		{name: "altered frame next to a loss, CRC never fits", layout: unprotected, damage: func(s stream) []byte { return hinted(s, altered(s)) }, lost: -1},
	}

	for _, tc := range testcases {
		for _, fixer := range []types.Fixer{audio.NewSilence(), audio.NewRepeat(), audio.NewFade(), audio.NewAuto()} {
			t.Run(tc.name+"/"+fixer.Name(), func(t *testing.T) {
				t.Parallel()

				s := tc.layout.build()
				input := tc.damage(s)
				out := fix(t, fixer, input)

				assert.True(t, bytes.Equal(tstest.WithoutPID(input, testAudioPID), tstest.WithoutPID(out, testAudioPID)), "other PIDs changed")
				if tc.lost < 0 {
					assert.True(t, bytes.Equal(input, out), "output differs from input")
					return
				}
				lost := make([]bool, len(s.frames))
				lost[tc.lost] = true
				assertFrames(t, s.concealed(t, lost, repeats(fixer)), out, testAudioPID, 0, false)
				assert.Zero(t, lossesOf(out, testAudioPID))
			})
		}
	}
}

func TestConceal_Select(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name       string
		streamType uint8
		want       bool
	}{
		{name: "ADTS audio", streamType: ts.StreamTypeAACADTS, want: true},
		{name: "MPEG-2 video", streamType: ts.StreamTypeMPEG2Video},
		{name: "private data", streamType: 0x06},
	}

	for _, tc := range testcases {
		for _, fixer := range []types.StreamFixer{audio.NewSilence(), audio.NewRepeat(), audio.NewFade(), audio.NewAuto()} {
			t.Run(tc.name+"/"+fixer.Name(), func(t *testing.T) {
				t.Parallel()

				stream := ts.Stream{PID: testAudioPID, Type: tc.streamType}
				handler := fixer.Select(ts.Program{Number: 1}, stream)
				if !tc.want {
					assert.Nil(t, handler)
					return
				}
				assert.NotNil(t, handler)
				// Every stream gets a handler with a state of its own.
				assert.NotSame(t, handler, fixer.Select(ts.Program{Number: 1}, stream))
			})
		}
	}
}

func TestConceal_SharedPass(t *testing.T) {
	t.Parallel()

	// A transformer that uses Select of a fixer directly, as a pass shared
	// with a video fixer does, gives what Fix gives.
	s := layout{frames: 24, second: true}.build()
	input := tstest.Drop(s.data, append(s.packetsOf(5, 6), s.pes[12][0]+1)...)

	for _, fixer := range []types.StreamFixer{audio.NewSilence(), audio.NewRepeat(), audio.NewFade(), audio.NewAuto()} {
		t.Run(fixer.Name(), func(t *testing.T) {
			t.Parallel()

			want := fix(t, fixer, input)
			got, err := io.ReadAll(ts.NewTransformer(bytes.NewReader(input), ts.Config{Select: fixer.Select}))
			assert.NoError(t, err)
			assert.True(t, bytes.Equal(want, got), "outputs differ")
			assert.False(t, bytes.Equal(input, got), "nothing was repaired")
		})
	}
}

func TestMaxFillTicks(t *testing.T) {
	t.Parallel()

	// The video fixers fill holes up to the same limit.
	assert.EqualValues(t, types.MaxFillTicks, audio.MaxFillTicks)
}

func TestConceal_NoTimestamps(t *testing.T) {
	t.Parallel()

	// Without any PTS no frame can be counted: damaged frames are removed,
	// intact frames stay and nothing is generated.
	s := layout{frames: 12, pts: func(i int) ts.Timestamp { return ts.NoTimestamp }}.build()
	first := s.pes[5][0]

	testcases := []struct {
		name  string
		input []byte
		want  [][]byte
	}{
		{name: "undamaged", input: s.data, want: s.frames},
		{name: "middle of a frame lost", input: tstest.Drop(s.data, first+1), want: append(s.frames[:5:5], s.frames[6:]...)},
		{name: "whole PES packet lost", input: tstest.Drop(s.data, s.packetsOf(5)...), want: append(s.frames[:5:5], s.frames[6:]...)},
		{name: "two frames damaged", input: tstest.Drop(s.data, first+1, s.pes[8][0]+1), want: append(append(s.frames[:5:5], s.frames[6:8]...), s.frames[9:]...)},
	}

	for _, tc := range testcases {
		for _, fixer := range []types.Fixer{audio.NewSilence(), audio.NewRepeat(), audio.NewFade(), audio.NewAuto()} {
			t.Run(tc.name+"/"+fixer.Name(), func(t *testing.T) {
				t.Parallel()

				out := fix(t, fixer, tc.input)
				es, err := tstest.ES(out, testAudioPID)
				assert.NoError(t, err)
				assert.True(t, bytes.Equal(bytes.Join(tc.want, nil), es), "elementary stream differs")
				assert.Zero(t, lossesOf(out, testAudioPID))
				assert.True(t, bytes.Equal(tstest.WithoutPID(tc.input, testAudioPID), tstest.WithoutPID(out, testAudioPID)), "other PIDs changed")
				units, err := tstest.UnitsOf(out, testAudioPID)
				assert.NoError(t, err)
				for i, u := range units {
					assert.False(t, u.Damaged(), "unit %d is damaged", i)
					assert.False(t, u.Header.PTS.Valid(), "unit %d has a PTS", i)
				}
			})
		}
	}
}

func TestConceal_Input(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name    string
		input   []byte
		want    []byte
		wantErr bool
	}{
		{name: "empty", input: []byte{}, want: []byte{}},
		{name: "no transport stream", input: bytes.Repeat([]byte("tsfixer"), 1000), wantErr: true},
		{name: "null packets", input: bytes.Repeat(ts.NullPacket(), 10), want: bytes.Repeat(ts.NullPacket(), 10)},
		{
			// Bytes that belong to no packet are not passed on.
			name:  "partial packet at the end",
			input: append(bytes.Repeat(ts.NullPacket(), 10), ts.NullPacket()[:100]...),
			want:  bytes.Repeat(ts.NullPacket(), 10),
		},
	}

	for _, tc := range testcases {
		for _, fixer := range []types.Fixer{audio.NewSilence(), audio.NewRepeat(), audio.NewFade(), audio.NewAuto()} {
			t.Run(tc.name+"/"+fixer.Name(), func(t *testing.T) {
				t.Parallel()

				output, err := fixer.Fix(bytes.NewReader(tc.input))
				assert.NoError(t, err)
				if !assert.NotNil(t, output) {
					return
				}
				// Errors of the input surface when the output is read.
				var got bytes.Buffer
				_, err = got.ReadFrom(output)
				if tc.wantErr {
					assert.Error(t, err)
					return
				}
				assert.NoError(t, err)
				assert.Equal(t, len(tc.want), got.Len())
				assert.True(t, bytes.Equal(tc.want, got.Bytes()))
			})
		}
	}
}

func TestConceal_Stream(t *testing.T) {
	t.Parallel()

	// A long stream with a loss every few frames must come out with every
	// frame in place, however the input is read.
	l := layout{frames: 400, pesSize: 720, lead: 100}
	s := l.build()
	var indices []int
	for n := 5; n < len(s.pes)-5; n += 7 {
		indices = append(indices, s.pes[n][0]+n%4)
	}
	input := tstest.Drop(s.data, indices...)
	expected := s.concealed(t, s.lost(indices...), false)

	testcases := []struct {
		name string
		size int
	}{
		{name: "one byte at a time", size: 1},
		{name: "odd chunks", size: 1000},
		{name: "large chunks", size: 1 << 20},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			output, err := audio.NewSilence().Fix(bytes.NewReader(input))
			assert.NoError(t, err)
			var out []byte
			buf := make([]byte, tc.size)
			for {
				n, err := output.Read(buf)
				out = append(out, buf[:n]...)
				if err != nil {
					break
				}
			}
			assertFrames(t, expected, out, testAudioPID, s.offsets[1], false)
			assert.Zero(t, lossesOf(out, testAudioPID))
		})
	}
}
