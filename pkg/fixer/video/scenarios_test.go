package video_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

// rowRange returns the rows from first to last.
func rowRange(first int, last int) (rows []int) {
	for row := first; row <= last; row++ {
		rows = append(rows, row)
	}
	return
}

// scenario is a damaged stream together with what the fixers have to make
// of it. Pictures are named by their index in decode order. The streams
// consist of groups of six pictures (I B B P B B) of 16 rows, every slice
// filling exactly two transport packets.
type scenario struct {
	name string
	// specs describes the pictures; nil means three groups of pictures.
	specs []frameSpec
	// damage returns the damaged stream.
	damage func(s *testStream) (data []byte)
	// remaining lists, for every picture the trim fixer has to rewrite, the
	// rows it keeps.
	remaining map[int][]int
	// synthesized lists, for every picture the slice fixer repairs, the rows
	// it replaces by copy slices. A damaged picture that is not listed is
	// expected to be trimmed to the rows of remaining.
	synthesized map[int][]int
	// backward tells which repaired B pictures copy their backward reference.
	backward map[int]bool
	// removed lists the pictures that are missing in the output of the trim
	// fixer.
	removed []int
	// freeze lists the pictures the freeze fixer has to synthesize, by
	// their time (see testStream.times), each with a code: "P5" is a P
	// picture with temporal_reference 5, "S8" such a picture behind the
	// sequence header of the I picture it replaces, "F3" a B picture that
	// repeats its forward reference picture and "K1" a B picture that
	// repeats its backward reference picture. A lower case letter ("p5")
	// stands for a picture that repeats one field of an original frame
	// instead of a frame that was synthesized.
	freeze map[int]string
	// slice lists the pictures the slice fixer has to synthesize as a
	// whole instead of repairing their rows.
	slice map[int]string
	// recoded lists, for every I picture the slice fixer turns into a P
	// picture, the rows it replaces by copy slices.
	recoded map[int][]int
	// frozen says that the slice fixer has to synthesize the pictures of
	// freeze, too.
	frozen bool
	// idle says that the freeze fixer and the slice fixer only trim,
	// because no intact I picture precedes the damage.
	idle bool
	// cut is the time of a picture every fixer keeps although it is cut
	// off, or 0.
	cut int
	// open is the number of continuity errors the freeze fixer and the
	// slice fixer leave on the video PID, to mark a loss they do not fill.
	open int
	// padded is the time of a picture that the freeze fixer and the slice
	// fixer pass on with more zero stuffing behind it, or 0.
	padded int
	// timeline lists the times of the pictures in the output of the freeze
	// fixer and the slice fixer; nil means one for every picture of specs.
	timeline []int
	// freezeOnly leaves the scenario to the freeze fixer.
	freezeOnly bool
	// packetsPerSlice is the number of transport packets of every slice;
	// zero means two.
	packetsPerSlice int
}

// The pictures that are frozen when the P picture of the second group of
// pictures of the synthetic streams is damaged or lost: the rest of the
// group and the B pictures behind the next I picture.
var frozenSecondP = map[int]string{9: "p5", 10: "K3", 11: "K4", 13: "F0", 14: "F1"}

// scenarios lists the damage patterns both fixers are tested with.
var scenarios = []scenario{
	{
		name: "rows in the middle of a P picture",
		damage: func(s *testStream) (data []byte) {
			data = s.dropRows(9, 6, 9)
			return
		},
		// The slice in front of the loss is complete by its syntax.
		remaining:   map[int][]int{9: append(rowRange(1, 5), rowRange(10, 16)...)},
		synthesized: map[int][]int{9: rowRange(6, 9)},
		freeze:      frozenSecondP,
	},
	{
		name: "16 packets of a B picture, which leaves no gap",
		damage: func(s *testStream) (data []byte) {
			data = s.dropRows(8, 4, 11)
			return
		},
		// The loss begins where a slice ends. That slice is well-formed,
		// so it stays although a row jump follows it.
		remaining:   map[int][]int{8: append(rowRange(1, 3), rowRange(12, 16)...)},
		synthesized: map[int][]int{8: rowRange(4, 11)},
		backward:    map[int]bool{8: true},
		freeze:      map[int]string{8: "k1"},
	},
	{
		name: "tail of a B picture that is nearer to its forward reference",
		damage: func(s *testStream) (data []byte) {
			data = s.dropRows(7, 14, 16)
			return
		},
		remaining:   map[int][]int{7: rowRange(1, 13)},
		synthesized: map[int][]int{7: rowRange(14, 16)},
		freeze:      map[int]string{7: "f0"},
	},
	{
		name: "rows in the middle of an I picture",
		damage: func(s *testStream) (data []byte) {
			data = s.dropRows(6, 3, 5)
			return
		},
		remaining: map[int][]int{6: append(rowRange(1, 2), rowRange(6, 16)...)},
		// The I picture becomes a P picture of the group before, and so do
		// the pictures up to the next I picture.
		freeze:  map[int]string{6: "s8", 7: "K6", 8: "K7", 9: "P11", 10: "K9", 11: "K10", 13: "F0", 14: "F1"},
		recoded: map[int][]int{6: rowRange(3, 5)},
	},
	{
		name: "16 packets from the middle of one slice of an I picture, which leaves no gap",
		specs: respecOne(6, func(spec *frameSpec) {
			spec.fat = true
		}),
		packetsPerSlice: 20,
		damage: func(s *testStream) (data []byte) {
			// Row 3 keeps its first packet and its last three packets, so
			// the start codes and the rows are all in place.
			first := s.rowPackets(6, 3, 3)[1]
			data = tstest.DropRange(s.data, first, first+16)
			return
		},
		// Only the syntax of the slice shows that it is broken.
		remaining: map[int][]int{6: append(rowRange(1, 2), rowRange(4, 16)...)},
		freeze:    map[int]string{6: "s8", 7: "K6", 8: "K7", 9: "P11", 10: "K9", 11: "K10", 13: "F0", 14: "F1"},
		recoded:   map[int][]int{6: {3}},
	},
	{
		name: "first row and last row",
		damage: func(s *testStream) (data []byte) {
			data = tstest.Drop(s.data, append(s.rowPackets(3, 1, 1), s.rowPackets(3, 16, 16)...)...)
			return
		},
		// The rows between the two losses do not reach the last row, so
		// nothing ties them to this picture: the trim fixer has no slice to
		// keep, and the slice fixer builds every row on the headers.
		synthesized: map[int][]int{3: rowRange(1, 16)},
		freeze:      map[int]string{3: "p5", 4: "K3", 5: "K4", 7: "F0", 8: "F1"},
		frozen:      true,
	},
	{
		name: "two losses in the middle of a picture",
		damage: func(s *testStream) (data []byte) {
			data = tstest.Drop(s.data, append(s.rowPackets(11, 3, 4), s.rowPackets(11, 9, 12)...)...)
			return
		},
		remaining:   map[int][]int{11: append(append(rowRange(1, 2), rowRange(5, 8)...), rowRange(13, 16)...)},
		synthesized: map[int][]int{11: append(rowRange(3, 4), rowRange(9, 12)...)},
		backward:    map[int]bool{11: true},
		freeze:      map[int]string{11: "k4"},
	},
	{
		name: "PES header of a picture, so that its slices follow the picture before",
		damage: func(s *testStream) (data []byte) {
			data = tstest.Drop(s.data, s.first[10])
			return
		},
		// The picture before is complete by the syntax of its last slice,
		// so only the picture without its header is replaced.
		removed: []int{10},
		freeze:  map[int]string{10: "f3"},
		frozen:  true,
	},
	{
		name: "a whole picture",
		damage: func(s *testStream) (data []byte) {
			data = tstest.DropRange(s.data, s.first[4], s.first[4]+33)
			return
		},
		removed: []int{4},
		freeze:  map[int]string{4: "f3"},
		frozen:  true,
	},
	{
		name: "tail of one picture and head of the next",
		damage: func(s *testStream) (data []byte) {
			packets := append(s.rowPackets(13, 10, 16), s.first[14])
			data = tstest.Drop(s.data, append(packets, s.rowPackets(14, 1, 3)...)...)
			return
		},
		remaining:   map[int][]int{13: rowRange(1, 9)},
		synthesized: map[int][]int{13: rowRange(10, 16)},
		removed:     []int{14},
		freeze:      map[int]string{13: "f0", 14: "k1"},
		slice:       map[int]string{14: "k1"},
	},
	{
		name: "rows of the next picture that would fit in",
		damage: func(s *testStream) (data []byte) {
			packets := append(s.rowPackets(9, 4, 16), s.first[10])
			data = tstest.Drop(s.data, append(packets, s.rowPackets(10, 1, 9)...)...)
			return
		},
		// Rows 10 to 16 behind the loss ascend and end the unit, but the
		// decode time of the next unit shows that a picture start is gone.
		remaining:   map[int][]int{9: rowRange(1, 3)},
		synthesized: map[int][]int{9: rowRange(4, 16)},
		removed:     []int{10},
		freeze:      frozenSecondP,
		frozen:      true,
	},
	{
		name: "row that shows up again behind a loss",
		specs: respecOne(9, func(spec *frameSpec) {
			spec.rowList = append([]int{1, 2, 3, 9}, rowRange(3, 16)...)
		}),
		damage: func(s *testStream) (data []byte) {
			data = s.dropRows(9, 4, 4)
			return
		},
		remaining:   map[int][]int{9: rowRange(1, 3)},
		synthesized: map[int][]int{9: rowRange(4, 16)},
		freeze:      frozenSecondP,
		frozen:      true,
	},
	{
		name: "unreadable PES header",
		damage: func(s *testStream) (data []byte) {
			// Invert the byte with the marker bits of the PES header.
			data = tstest.Corrupt(s.data, s.first[9], 4+6, 1)
			return
		},
		removed: []int{9},
		freeze:  frozenSecondP,
		frozen:  true,
	},
	{
		name: "every slice of a picture",
		damage: func(s *testStream) (data []byte) {
			data = s.dropRows(15, 1, 16)
			return
		},
		// Nothing is left to trim to, so the trim fixer removes the picture;
		// the slice fixer still has the headers to build on.
		synthesized: map[int][]int{15: rowRange(1, 16)},
		freeze:      map[int]string{15: "p5", 16: "K3", 17: "K4"},
		frozen:      true,
	},
	{
		name: "end of the recording in the middle of a picture",
		damage: func(s *testStream) (data []byte) {
			data = s.data[:(s.first[17]+1+8*s.packetsPerSlice)*ts.PacketSize]
			return
		},
		// No fixer takes the end of the input for damage.
		cut: 17,
	},
	{
		name: "picture in front of the first sequence header",
		specs: append([]frameSpec{
			{codingType: video.PictureTypeP, temporalReference: 5},
			{codingType: video.PictureTypeB, temporalReference: 3},
			{codingType: video.PictureTypeB, temporalReference: 4},
		}, gops(1)...),
		damage: func(s *testStream) (data []byte) {
			data = s.dropRows(0, 5, 8)
			return
		},
		// Without a sequence header neither the number of rows nor the
		// width of a row is known: nothing behind the loss can be trusted
		// and nothing can be synthesized.
		remaining: map[int][]int{0: rowRange(1, 3)},
		idle:      true,
	},
}

// respecOne returns three groups of pictures with change applied to the
// picture with the given index.
func respecOne(index int, change func(spec *frameSpec)) (specs []frameSpec) {
	specs = gops(3)
	change(&specs[index])
	return
}

// stream builds the stream of the scenario.
func (sc scenario) stream() (s *testStream) {
	specs := sc.specs
	if specs == nil {
		specs = gops(3)
	}
	packets := sc.packetsPerSlice
	if packets == 0 {
		packets = 2
	}
	s = buildStream(specs, packets)
	return
}

// pictureIndex returns the index in decode order of the picture of u.
func pictureIndex(u *ts.Unit) (index int) {
	index = int(u.Header.DecodeTime().Sub(ts.Timestamp(900000)) / testFramePeriod)
	return
}

// checkStream asserts what holds for the output of a fixer whatever the
// scenario is: whole packets, other PIDs untouched, the video PID continuous.
func checkStream(t *testing.T, damaged []byte, out []byte, open int) {
	t.Helper()
	assert.Zero(t, len(out)%ts.PacketSize)
	assert.Equal(t, tstest.WithoutPID(damaged, testVideoPID), tstest.WithoutPID(out, testVideoPID))
	assert.Equal(t, open, continuityErrorsOn(out, testVideoPID))
}

// checkTrimmed asserts that es holds the headers of the original picture
// and exactly the given rows of it, unchanged.
func checkTrimmed(t *testing.T, original []byte, es []byte, rows []int) {
	t.Helper()
	if !assert.Equal(t, rows, rowsOf(es)) {
		return
	}
	for _, row := range rows {
		assert.Equal(t, sliceBytes(original, row), sliceBytes(es, row), "row %d", row)
	}
	first := video.ScanElements(original, nil, true)[0]
	assert.Equal(t, original[:first.End], es[:first.End])
}
