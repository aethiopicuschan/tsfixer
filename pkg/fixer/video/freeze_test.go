package video_test

import (
	"bytes"
	"slices"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

// shiftFrom returns three groups of pictures in which the time stamps of
// the pictures from index first on are moved by shift frame periods.
func shiftFrom(first int, shift int) (specs []frameSpec) {
	specs = gops(3)
	for i := first; i < len(specs); i++ {
		specs[i].shift = shift
	}
	return
}

// unfilledPictures is the smallest number of missing pictures that is not
// filled in: one more than fits into types.MaxFillTicks.
const unfilledPictures = types.MaxFillTicks/testFramePeriod + 1

// times returns the times from first to last.
func times(first int, last int) (list []int) {
	list = rowRange(first, last)
	return
}

// freezeScenarios lists the damage patterns that only matter to the fixers
// that follow the references of the pictures: the freeze fixer and the
// slice fixer.
var freezeScenarios = []scenario{
	{
		name: "a whole I picture",
		damage: func(s *testStream) (data []byte) {
			data = tstest.DropRange(s.data, s.first[6], s.first[6]+33)
			return
		},
		// The lost picture is a reference picture by its place in the
		// pattern, and what follows it is frozen up to the next I picture.
		// The B picture in front of the loss only loses the bytes that
		// are left of the lost picture behind it.
		freeze: map[int]string{6: "p8", 7: "K6", 8: "K7", 9: "P11", 10: "K9", 11: "K10", 13: "F0", 14: "F1"},
		frozen: true,
	},
	{
		name: "three pictures in a row",
		damage: func(s *testStream) (data []byte) {
			data = tstest.DropRange(s.data, s.first[8], s.first[10]+33)
			return
		},
		// B, P and B are lost.
		freeze: map[int]string{8: "k1", 9: "p5", 10: "K3", 11: "K4", 13: "F0", 14: "F1"},
		frozen: true,
	},
	{
		name:  "picture lost without a gap while another stream lost packets",
		specs: shiftFrom(9, 1),
		damage: func(s *testStream) (data []byte) {
			data = tstest.Drop(s.data, s.audio[8])
			return
		},
		// The picture that is due at 9 is a reference picture by its
		// place in the pattern, so the pictures behind it are frozen.
		freeze:   map[int]string{9: "p5", 10: "P6", 11: "K4", 12: "K5", 14: "F0", 15: "F1"},
		frozen:   true,
		timeline: times(0, 18),
	},
	{
		name: "PES packets out of order behind a loss",
		specs: func() (specs []frameSpec) {
			specs = gops(3)
			specs[10].shift, specs[11].shift = 1, -1
			return
		}(),
		damage: func(s *testStream) (data []byte) {
			packets := append(s.rowPackets(9, 5, 9), s.rowPackets(10, 4, 6)...)
			data = tstest.Drop(s.data, append(packets, s.rowPackets(11, 4, 6)...)...)
			return
		},
		// The picture that is due is filled in when its successor shows
		// up first; when it arrives after all, its place is taken.
		freeze:     frozenSecondP,
		freezeOnly: true,
	},
	{
		name:  "discontinuity of the clock behind a loss",
		specs: shiftFrom(9, 10),
		damage: func(s *testStream) (data []byte) {
			data = s.dropRows(8, 4, 11)
			// discontinuity_indicator of the PCR packet in front of picture 9.
			data[(s.first[9]-1-16)*ts.PacketSize+5] |= 0x80
			return
		},
		// The hole in the time stamps is no loss: nothing is filled in.
		freeze:      map[int]string{8: "k1"},
		synthesized: map[int][]int{8: rowRange(4, 11)},
		backward:    map[int]bool{8: true},
		timeline:    append(times(0, 8), times(19, 27)...),
	},
	{
		name:  "hole in the time stamps that is too long to fill",
		specs: shiftFrom(9, unfilledPictures),
		damage: func(s *testStream) (data []byte) {
			data = s.dropRows(8, 4, 11)
			return
		},
		// The picture in front of the hole is rewritten, which renumbers
		// the packets behind it, so the loss is marked anew.
		freeze:      map[int]string{8: "k1"},
		synthesized: map[int][]int{8: rowRange(4, 11)},
		backward:    map[int]bool{8: true},
		timeline:    append(times(0, 8), times(9+unfilledPictures, 17+unfilledPictures)...),
		open:        1,
	},
	{
		name: "closed group of pictures behind a frozen one",
		specs: respecOne(12, func(spec *frameSpec) {
			spec.closed = true
		}),
		damage: func(s *testStream) (data []byte) {
			data = s.dropRows(9, 1, 16)
			return
		},
		// The B pictures behind the next I picture do not use the frozen
		// reference picture, so they stay.
		freeze: map[int]string{9: "p5", 10: "K3", 11: "K4"},
		frozen: true,
	},
	{
		name: "B picture that has only one reference picture",
		damage: func(s *testStream) (data []byte) {
			data = s.dropRows(1, 6, 9)
			return
		},
		freeze:      map[int]string{1: "k0"},
		synthesized: map[int][]int{1: rowRange(6, 9)},
		backward:    map[int]bool{1: true},
	},
	{
		name: "unreadable picture header of a B picture",
		specs: respecOne(10, func(spec *frameSpec) {
			spec.junk = true
		}),
		damage: func(s *testStream) (data []byte) {
			data = s.data
			return
		},
		// The time stamps tell what kind of picture it was.
		freeze: map[int]string{10: "f3"},
		frozen: true,
	},
	{
		name: "unreadable picture header of a P picture",
		specs: respecOne(9, func(spec *frameSpec) {
			spec.junk = true
		}),
		damage: func(s *testStream) (data []byte) {
			data = s.data
			return
		},
		freeze: frozenSecondP,
		frozen: true,
	},
	{
		name: "head of a picture lost without a gap",
		damage: func(s *testStream) (data []byte) {
			// 16 packets: the PES header of picture 10 and its first rows.
			// Its other rows follow the complete picture 9.
			data = tstest.DropRange(s.data, s.first[10], s.first[10]+16)
			return
		},
		// Picture 9 keeps the zero stuffing in front of the rows that are
		// left of picture 10.
		freeze: map[int]string{10: "f3"},
		frozen: true,
		padded: 9,
	},
	{
		name: "sequence_end_code behind a damaged P picture",
		specs: respecOne(9, func(spec *frameSpec) {
			spec.suffix = []byte{0, 0, 1, video.CodeSequenceEnd}
		}),
		damage: func(s *testStream) (data []byte) {
			data = s.dropRows(9, 6, 9)
			return
		},
		freeze:      frozenSecondP,
		synthesized: map[int][]int{9: rowRange(6, 9)},
	},
	{
		name: "two pictures in one PES packet in front of the damage",
		specs: respecOne(7, func(spec *frameSpec) {
			spec.suffix = codedPicture(frameSpec{codingType: video.PictureTypeB, temporalReference: 1}, 1, 1, 0)
		}),
		damage: func(s *testStream) (data []byte) {
			data = tstest.Drop(s.data, append(s.rowPackets(9, 6, 9), s.rowPackets(13, 6, 9)...)...)
			return
		},
		// Pictures cannot be counted in such a stream. It is only trimmed
		// until the next I picture, behind which it is followed again.
		remaining:   map[int][]int{9: append(rowRange(1, 5), rowRange(10, 16)...)},
		idle:        true,
		freeze:      map[int]string{13: "k0"},
		synthesized: map[int][]int{13: rowRange(6, 9)},
	},
	{
		name: "PES packet without time stamps in front of the damage",
		specs: respecOne(8, func(spec *frameSpec) {
			spec.untimed = true
		}),
		damage: func(s *testStream) (data []byte) {
			data = tstest.Drop(s.data, append(s.rowPackets(9, 6, 9), s.rowPackets(13, 6, 9)...)...)
			return
		},
		remaining:   map[int][]int{9: append(rowRange(1, 5), rowRange(10, 16)...)},
		idle:        true,
		freeze:      map[int]string{13: "k0"},
		synthesized: map[int][]int{13: rowRange(6, 9)},
		timeline:    append(times(0, 7), times(9, 17)...),
	},
}

// synthesizedPicture returns the elementary stream the fixers write for a
// picture with the given code (see scenario.freeze), and its coding type.
func synthesizedPicture(code string) (es []byte, codingType uint8) {
	reference, err := strconv.Atoi(code[1:])
	if err != nil {
		panic(err)
	}
	p := video.RepeatPicture{
		TemporalReference: reference,
		CodingType:        video.PictureTypeB,
		Extension:         testExtension(video.PictureTypeP, video.StructureFrame),
		MBWidth:           testMBWidth,
		MBHeight:          testMBHeight,
	}
	// A lower case letter stands for a picture that repeats one field of
	// an original frame: the bottom field, which is shown last, when the
	// frame is shown before the picture, and the top field otherwise.
	switch code[0] {
	case 's':
		p.Field = 2
		fallthrough
	case 'S':
		es = sequenceHeaders(testWidth, testHeight, false)
		p.CodingType = video.PictureTypeP
	case 'p':
		p.Field = 2
		fallthrough
	case 'P':
		p.CodingType = video.PictureTypeP
	case 'k':
		p.Field = 1
		fallthrough
	case 'K':
		p.Backward = true
	case 'f':
		p.Field = 2
	}
	codingType = p.CodingType
	es = video.AppendRepeatPicture(es, p)
	return
}

// checkRepaired asserts that es is the original picture with exactly the
// given rows replaced by copy slices.
func checkRepaired(t *testing.T, original []byte, es []byte, codingType uint8, synthesized []int, backward bool) {
	t.Helper()
	if !assert.Equal(t, allRows(), rowsOf(es)) {
		return
	}
	first := video.ScanElements(original, nil, true)[0]
	assert.Equal(t, original[:first.End], es[:first.End])
	// What follows the slices stays.
	assert.Equal(t, bytes.HasSuffix(original, []byte{0, 0, 1, video.CodeSequenceEnd}), bytes.HasSuffix(es, []byte{0, 0, 1, video.CodeSequenceEnd}))
	// The quantiser of a copy slice is the one of the first intact slice.
	intact := 1
	for slices.Contains(synthesized, intact) {
		intact++
	}
	for _, row := range allRows() {
		want := sliceBytes(original, row)
		if slices.Contains(synthesized, row) {
			copied := video.CopySlice{Row: row, MBWidth: testMBWidth, CodingType: codingType, Backward: backward}
			if intact <= testMBHeight {
				copied.QuantiserScaleCode = original[sliceOffset(original, intact)+4] >> 3
			}
			want = video.AppendCopySlice(nil, copied)
		}
		assert.Equal(t, want, sliceBytes(es, row), "row %d", row)
	}
}

// checkConcealed runs fixer over the damaged stream of tc and asserts that
// the pictures of whole are synthesized, that the rows of the pictures of
// tc.synthesized are repaired if rows is set, and that every other picture
// is the original one.
func checkConcealed(t *testing.T, tc scenario, fixer types.Fixer, whole map[int]string, rows bool) {
	t.Helper()
	s := tc.stream()
	damaged := tc.damage(s)
	out := fix(t, fixer, damaged)
	checkStream(t, damaged, out, tc.open)

	seen := []int{}
	// shift is what the temporal_reference of the pictures of a group is
	// moved by whose I picture was recoded.
	shift := 0
	for _, u := range videoUnits(t, out) {
		// A loss that is marked shows as a gap behind the unit in front.
		assert.True(t, !u.Damaged() || tc.open > 0)
		if !u.Header.PTS.Valid() {
			continue
		}
		time := pictureIndex(u)
		seen = append(seen, time)
		code, replaced := whole[time]
		if replaced {
			want, codingType := synthesizedPicture(code)
			assert.Equal(t, want, u.Payload, "picture at %d", time)
			header := videoHeader(time, codingType)
			assert.Equal(t, header.PTS, u.Header.PTS, "picture at %d", time)
			assert.Equal(t, header.DecodeTime(), u.Header.DecodeTime(), "picture at %d", time)
			continue
		}
		position := s.position(time)
		if !assert.GreaterOrEqual(t, position, 0, "picture at %d", time) {
			continue
		}
		original := s.pictures[position]
		lost, recoded := tc.recoded[time]
		if s.specs[position].codingType == video.PictureTypeI {
			shift = 0
		}
		if rows && recoded {
			shift = s.specs[position-3].temporalReference + 3 - s.specs[position].temporalReference
			checkRecoded(t, original, u.Payload, s.specs[position], shift, lost)
			continue
		}
		original = renumbered(original, shift)
		synthesized, repaired := tc.synthesized[time]
		remaining, trimmed := tc.remaining[time]
		switch {
		case tc.cut != 0 && time == tc.cut:
			assert.Less(t, len(u.Payload), len(original))
			assert.True(t, bytes.HasPrefix(original, u.Payload))
		case tc.padded != 0 && time == tc.padded:
			assert.Greater(t, len(u.Payload), len(original))
			assert.Equal(t, bytes.TrimRight(original, "\x00"), bytes.TrimRight(u.Payload, "\x00"))
		case tc.idle && trimmed:
			checkTrimmed(t, original, u.Payload, remaining)
		case rows && repaired:
			checkRepaired(t, original, u.Payload, s.specs[position].codingType, synthesized, tc.backward[time])
		default:
			assert.Equal(t, original, u.Payload, "picture at %d", time)
		}
	}
	want := tc.timeline
	if want == nil {
		want = times(0, len(s.pictures)-1)
	}
	assert.Equal(t, want, seen)
}

func TestFreeze(t *testing.T) {
	t.Parallel()

	fixer := video.NewFreeze()
	assert.Equal(t, types.TypeVideo, fixer.Type())
	assert.Equal(t, "freeze", fixer.Name())
}

func TestFreeze_Fix(t *testing.T) {
	t.Parallel()

	for _, tc := range slices.Concat(scenarios, freezeScenarios) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			checkConcealed(t, tc, video.NewFreeze(), tc.freeze, false)
		})
	}
}
