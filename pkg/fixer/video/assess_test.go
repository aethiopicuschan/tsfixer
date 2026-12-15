package video_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

// rowFlags returns the row states of a picture of testMBHeight rows in
// which the given rows are not intact.
func rowFlags(missing ...int) (rows []bool) {
	rows = make([]bool, testMBHeight)
	for i := range rows {
		rows[i] = true
	}
	for _, row := range missing {
		rows[row-1] = false
	}
	return
}

// withSuspect moves the two packets of the audio PES packet behind picture
// from into picture to and drops the first of them, so that the loss is
// noticed in the middle of that picture: packets video packets into it.
func withSuspect(s *testStream, from int, to int, packets int) (data []byte) {
	all := tstest.Split(s.data)
	audio := all[s.audio[from]+1]
	at := s.first[to] + packets
	for i, p := range all {
		if i == s.audio[from] || i == s.audio[from]+1 {
			continue
		}
		if i == at {
			data = append(data, audio...)
		}
		data = append(data, p...)
	}
	return
}

func TestAssess(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name   string
		specs  []frameSpec
		damage func(s *testStream) (data []byte)
		// packetsPerSlice is the number of transport packets of every
		// slice; zero means two.
		packetsPerSlice int
		// unit is the index of the unit to look at.
		unit int
		want video.Assessment
		// wantOrphanSlices is the number of slices without a picture.
		wantOrphanSlices int
	}{
		{
			name: "intact I picture carries the sequence",
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 6,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeI, TemporalReference: 2, Decodable: true, Group: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags()}},
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "B picture next to its backward reference",
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 8,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeB, TemporalReference: 1, Decodable: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags(), Backward: true}},
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "B picture next to its forward reference",
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 7,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeB, TemporalReference: 0, Decodable: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags()}},
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "B picture that knows only one reference picture copies that one",
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 1,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeB, TemporalReference: 0, Decodable: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags(), Backward: true}},
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "last unit has no successor",
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 17,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeB, TemporalReference: 4, Decodable: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags(), Backward: true}},
				NextDelta: video.UnknownDelta,
				LostAfter: video.UnknownCount,
			},
		},
		{
			name: "picture in front of the first sequence header cannot be checked row by row",
			specs: append([]frameSpec{
				{codingType: video.PictureTypeP, temporalReference: 5},
			}, gops(1)...),
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 0,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeP, TemporalReference: 5, Decodable: true}},
				NextDelta: testFramePeriod,
				LostAfter: video.UnknownCount,
			},
		},
		{
			name: "loss with a gap",
			damage: func(s *testStream) (data []byte) {
				data = s.dropRows(9, 6, 9)
				return
			},
			unit: 9,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeP, TemporalReference: 5, Decodable: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags(6, 7, 8, 9), Missing: 4}},
				Damaged:   true,
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "loss of 16 packets is found without a gap",
			damage: func(s *testStream) (data []byte) {
				data = s.dropRows(9, 6, 13)
				return
			},
			unit: 9,
			want: video.Assessment{
				// The slice of row 5 ends where the loss begins: it is
				// well-formed and stays.
				Pictures:  []video.Picture{{CodingType: video.PictureTypeP, TemporalReference: 5, Decodable: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags(6, 7, 8, 9, 10, 11, 12, 13), Missing: 8}},
				Damaged:   true,
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "loss of 16 packets inside one slice is found by its syntax",
			specs: respecOne(6, func(spec *frameSpec) {
				spec.fat = true
			}),
			packetsPerSlice: 20,
			damage: func(s *testStream) (data []byte) {
				first := s.rowPackets(6, 7, 7)[1]
				data = tstest.DropRange(s.data, first, first+16)
				return
			},
			unit: 6,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeI, TemporalReference: 2, Decodable: true, Group: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags(7), Missing: 1}},
				Damaged:   true,
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "slice in front of a row jump is given up where the syntax cannot be read",
			specs: respec(func(spec *frameSpec) {
				spec.chroma422 = true
			}),
			damage: func(s *testStream) (data []byte) {
				data = s.dropRows(9, 6, 13)
				return
			},
			unit: 9,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeP, TemporalReference: 5, Decodable: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags(5, 6, 7, 8, 9, 10, 11, 12, 13), Missing: 9}},
				Damaged:   true,
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "last slice of a short picture is given up where the syntax cannot be read",
			specs: respec(func(spec *frameSpec) {
				spec.chroma422 = true
				if spec.temporalReference == 5 {
					spec.rows = testMBHeight - 2
				}
			}),
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 9,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeP, TemporalReference: 5, Decodable: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags(14, 15, 16), Missing: 3}},
				Damaged:   true,
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "undamaged picture with long slices",
			specs: respecOne(6, func(spec *frameSpec) {
				spec.fat = true
			}),
			packetsPerSlice: 20,
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 6,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeI, TemporalReference: 2, Decodable: true, Group: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags()}},
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "rows that were removed before leave the other slices intact",
			specs: respecOne(9, func(spec *frameSpec) {
				spec.rowList = append(rowRange(1, 5), rowRange(9, 14)...)
			}),
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 9,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeP, TemporalReference: 5, Decodable: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags(6, 7, 8, 15, 16), Missing: 5}},
				Damaged:   true,
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "slice that ends before the end of its row",
			specs: respecOne(9, func(spec *frameSpec) {
				spec.short = 4
			}),
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 9,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeP, TemporalReference: 5, Decodable: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags(4), Missing: 1}},
				Damaged:   true,
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "lost PES header leaves orphans and a hole in the decode times",
			damage: func(s *testStream) (data []byte) {
				data = tstest.Drop(s.data, s.first[10], s.first[11])
				return
			},
			unit: 9,
			want: video.Assessment{
				// The picture itself is complete by the syntax of its last
				// slice.
				Pictures:  []video.Picture{{CodingType: video.PictureTypeP, TemporalReference: 5, Decodable: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags()}},
				Damaged:   true,
				Orphans:   true,
				NextDelta: 3 * testFramePeriod,
				LostAfter: 2,
			},
			wantOrphanSlices: 2 * testMBHeight,
		},
		{
			name: "lost coding extension makes the picture undecodable",
			damage: func(s *testStream) (data []byte) {
				// Cut the picture_coding_extension out of the first packet
				// by corrupting its identifier.
				data = tstest.Corrupt(s.data, s.first[9], 4+19+9+4, 1)
				return
			},
			unit: 9,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeP, TemporalReference: 5}},
				Damaged:   true,
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "suspect inside a picture is no damage",
			damage: func(s *testStream) (data []byte) {
				data = withSuspect(s, 8, 9, 20)
				return
			},
			unit: 9,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeP, TemporalReference: 5, Decodable: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags()}},
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "several slices in a row",
			specs: respecOne(9, func(spec *frameSpec) {
				for row := 1; row <= testMBHeight; row++ {
					spec.rowList = append(spec.rowList, row, row)
				}
			}),
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 9,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeP, TemporalReference: 5, Decodable: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags()}},
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "two pictures in one PES packet",
			specs: respecOne(9, func(spec *frameSpec) {
				spec.suffix = codedPicture(frameSpec{codingType: video.PictureTypeB, temporalReference: 4}, 1, 1, 0)
			}),
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 9,
			want: video.Assessment{
				Pictures: []video.Picture{
					{CodingType: video.PictureTypeP, TemporalReference: 5, Decodable: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags()},
					{CodingType: video.PictureTypeB, TemporalReference: 4, Decodable: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags(), Backward: true},
				},
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "sequence_end_code behind the last slice",
			specs: respecOne(9, func(spec *frameSpec) {
				spec.suffix = []byte{0, 0, 1, video.CodeSequenceEnd}
			}),
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 9,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeP, TemporalReference: 5, Decodable: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags()}},
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "slice of a row the picture does not have",
			specs: respecOne(9, func(spec *frameSpec) {
				spec.rows = testMBHeight + 1
			}),
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 9,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeP, TemporalReference: 5, Decodable: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags()}},
				Damaged:   true,
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "picture that ends before its last row",
			specs: respecOne(9, func(spec *frameSpec) {
				spec.rows = testMBHeight - 2
			}),
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 9,
			want: video.Assessment{
				// The last slice there is well-formed, so only the rows
				// behind it are missing.
				Pictures:  []video.Picture{{CodingType: video.PictureTypeP, TemporalReference: 5, Decodable: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags(15, 16), Missing: 2}},
				Damaged:   true,
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "garbage behind the picture header",
			specs: respecOne(9, func(spec *frameSpec) {
				spec.junk = true
			}),
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 9,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeP, TemporalReference: 5}},
				Damaged:   true,
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "extensions and user data that follow nothing",
			specs: respecOne(9, func(spec *frameSpec) {
				spec.prefix = append([]byte{0, 0, 1, video.CodeUserData, 'x', 0, 0, 1, video.CodeExtension, 0x10},
					video.AppendPictureCodingExtension(nil, testExtension(video.PictureTypeP, video.StructureFrame))...)
			}),
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 9,
			want: video.Assessment{
				Pictures:  []video.Picture{{CodingType: video.PictureTypeP, TemporalReference: 5, Decodable: true, HasSequence: true, MBWidth: testMBWidth, Rows: rowFlags()}},
				Damaged:   true,
				NextDelta: testFramePeriod,
			},
		},
		{
			name: "sequence too high for plain slice start codes is untouchable",
			specs: respecOne(6, func(spec *frameSpec) {
				spec.height = 2816
			}),
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 6,
			want: video.Assessment{
				Pictures:    []video.Picture{{CodingType: video.PictureTypeI, TemporalReference: 2, Decodable: true, Group: true, HasSequence: true, MBWidth: testMBWidth}},
				Untouchable: true,
				NextDelta:   testFramePeriod,
			},
		},
		{
			name: "field picture is untouchable",
			specs: respec(func(spec *frameSpec) {
				spec.structure = video.StructureBottom
				spec.rows = testMBHeight / 2
			}),
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 3,
			want: video.Assessment{
				Pictures:    []video.Picture{{CodingType: video.PictureTypeP, TemporalReference: 5, Decodable: true, HasSequence: true, MBWidth: testMBWidth}},
				Untouchable: true,
				NextDelta:   testFramePeriod,
			},
		},
		{
			name: "MPEG-1 video is untouchable",
			specs: respec(func(spec *frameSpec) {
				spec.legacy = true
			}),
			damage: func(s *testStream) (data []byte) {
				data = s.data
				return
			},
			unit: 3,
			want: video.Assessment{
				Pictures:    []video.Picture{{CodingType: video.PictureTypeP, TemporalReference: 5}},
				Damaged:     true,
				Untouchable: true,
				NextDelta:   testFramePeriod,
				LostAfter:   video.UnknownCount,
			},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			specs := tc.specs
			if specs == nil {
				specs = gops(3)
			}
			packets := tc.packetsPerSlice
			if packets == 0 {
				packets = 2
			}
			units := videoUnits(t, tc.damage(buildStream(specs, packets)))
			assessments := video.Assess(units)
			if !assert.Greater(t, len(assessments), tc.unit) {
				return
			}
			got := assessments[tc.unit]
			orphans := 0
			for i, code := range got.Codes {
				if code >= 0x01 && code <= 0xAF && got.Owners[i] < 0 {
					orphans++
					assert.False(t, got.Intact[i])
				}
			}
			assert.Equal(t, tc.wantOrphanSlices, orphans)
			got.Codes, got.Intact, got.Owners = nil, nil, nil
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestAssess_Timestamps(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name      string
		change    func(units []*ts.Unit)
		wantDelta int64
		wantLost  int
	}{
		{
			name:      "consecutive pictures",
			change:    func(units []*ts.Unit) {},
			wantDelta: testFramePeriod,
			wantLost:  0,
		},
		{
			name: "time stamp wrap",
			change: func(units []*ts.Unit) {
				units[3].Header.DTS = ts.Timestamp(1<<33 - 1000)
				units[4].Header.PTS = ts.Timestamp(2003 + 4*testFramePeriod)
			},
			wantDelta: 5 * testFramePeriod,
			wantLost:  4,
		},
		{
			name: "decode time that does not advance",
			change: func(units []*ts.Unit) {
				units[4].Header.PTS = units[3].Header.DTS.Add(-testFramePeriod)
			},
			wantDelta: video.UnknownDelta,
			wantLost:  video.UnknownCount,
		},
		{
			name: "discontinuity in the next unit",
			change: func(units []*ts.Unit) {
				units[4].Discontinuity = true
			},
			wantDelta: video.UnknownDelta,
			wantLost:  video.UnknownCount,
		},
		{
			name: "discontinuity in the unit itself",
			change: func(units []*ts.Unit) {
				units[3].Discontinuity = true
			},
			wantDelta: video.UnknownDelta,
			wantLost:  video.UnknownCount,
		},
		{
			name: "PCR discontinuity",
			change: func(units []*ts.Unit) {
				units[4].PCRDiscontinuity = true
			},
			wantDelta: video.UnknownDelta,
			wantLost:  video.UnknownCount,
		},
		{
			name: "next unit without time stamps",
			change: func(units []*ts.Unit) {
				units[4].Header.PTS = ts.NoTimestamp
			},
			wantDelta: video.UnknownDelta,
			wantLost:  video.UnknownCount,
		},
		{
			name: "next unit with a lost PES header",
			change: func(units []*ts.Unit) {
				units[4].HeaderLost = true
			},
			wantDelta: video.UnknownDelta,
			wantLost:  video.UnknownCount,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			units := videoUnits(t, buildStream(gops(1), 1).data)
			tc.change(units)
			got := video.Assess(units)[3]
			assert.Equal(t, tc.wantDelta, got.NextDelta)
			assert.Equal(t, tc.wantLost, got.LostAfter)
		})
	}
}

func TestAssess_SplitUnit(t *testing.T) {
	t.Parallel()

	units := videoUnits(t, buildStream(gops(1), 1).data)
	units[3].Closed = ts.CloseSplit
	units[4].Continuation = true
	got := video.Assess(units)
	assert.True(t, got[3].Untouchable)
	assert.True(t, got[4].Untouchable)
	assert.False(t, got[2].Untouchable)
	// The reference pictures are unknown behind a picture that was not read.
	assert.False(t, got[5].Untouchable)
	assert.Empty(t, got[4].Pictures)
}

func TestAssess_NoStartCode(t *testing.T) {
	t.Parallel()

	units := videoUnits(t, buildStream(gops(1), 1).data)
	units[3].Payload = []byte{0x12, 0x34, 0x00, 0x00}
	got := video.Assess(units)
	// Nothing to judge and nothing to fix: such a unit is kept as it is.
	assert.Empty(t, got[3].Pictures)
	assert.Empty(t, got[3].Codes)
	assert.False(t, got[3].Damaged)
	assert.False(t, got[3].Untouchable)
	assert.False(t, got[4].Untouchable)
}
