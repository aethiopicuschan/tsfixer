package video_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

// mergedI is the picture of the merged streams whose PES packet loses its
// first transport packet, which joins it to the B picture in front.
const mergedI = 6

// mergedStream returns three groups of pictures in which the headers of the
// I picture mergedI spill from the first transport packet of its PES packet
// into the second one, so that the loss of the first one leaves its
// group_of_pictures_header and picture_header behind bytes that belong to
// nothing.
func mergedStream() (s *testStream) {
	specs := gops(3)
	specs[mergedI].spill = 8
	s = buildStream(specs, 2)
	return
}

// packetsOfRows returns the transport packets that carry bytes of the slices
// of the rows from first to last of picture index, whose slices need not be
// aligned with the packets.
func packetsOfRows(s *testStream, index int, first int, last int) (packets []int) {
	es := s.pictures[index]
	end := len(es)
	if last < testMBHeight {
		end = sliceOffset(es, last+1)
	}
	seen := map[int]bool{}
	for offset := sliceOffset(es, first); offset < end; offset++ {
		if packet := tstest.PacketAt(s.data, testVideoPID, index, offset); !seen[packet] {
			seen[packet] = true
			packets = append(packets, packet)
		}
	}
	return
}

// pictureStarts counts the picture_start_codes of an elementary stream.
func pictureStarts(es []byte) (n int) {
	for _, e := range video.ScanElements(es, nil, true) {
		if e.Code == video.CodePicture {
			n++
		}
	}
	return
}

func TestFix_MergedPictures(t *testing.T) {
	t.Parallel()

	s := mergedStream()
	// group is where the part of the I picture that survives the loss
	// begins.
	group := bytes.Index(s.pictures[mergedI], []byte{0, 0, 1, video.CodeGroup})
	survivor := s.pictures[mergedI][group:]
	lostHead := []int{s.first[mergedI]}

	fixers := []types.Fixer{video.NewTrim(), video.NewFreeze(), video.NewSlice(), video.NewMV(), video.NewAuto()}
	testCases := []struct {
		name   string
		damage []int
		// brokenB and brokenI tell which of the two pictures of the merged
		// unit lost rows besides.
		brokenB bool
		brokenI bool
	}{
		{
			name:   "both pictures intact",
			damage: lostHead,
		},
		{
			name:    "the B picture in front lost rows",
			damage:  append(s.rowPackets(mergedI-1, 6, 9), lostHead...),
			brokenB: true,
		},
		{
			name:    "the I picture lost rows",
			damage:  append(packetsOfRows(s, mergedI, 15, 16), lostHead...),
			brokenI: true,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			damaged := tstest.Drop(s.data, tc.damage...)
			assessments := video.Assess(videoUnits(t, damaged))
			if !assert.Len(t, assessments, len(s.pictures)-1) {
				return
			}
			merged := assessments[mergedI-1]
			assert.True(t, merged.Damaged)
			if assert.Len(t, merged.Pictures, 2) {
				assert.Equal(t, tc.brokenB, merged.Pictures[0].Missing > 0)
				assert.Equal(t, tc.brokenI, merged.Pictures[1].Missing > 0)
			}
			// Nothing is lost between the two pictures and the next unit.
			assert.Equal(t, 0, merged.LostAfter)

			var trimmed []ts.PES
			for _, fixer := range fixers {
				out := fix(t, fixer, damaged)
				pes, err := tstest.PESOf(out, testVideoPID)
				if !assert.NoError(t, err, fixer.Name()) || !assert.Len(t, pes, len(s.pictures)-1, fixer.Name()) {
					continue
				}
				if trimmed == nil {
					trimmed = pes
				}
				es, err := tstest.ES(out, testVideoPID)
				assert.NoError(t, err, fixer.Name())
				// No picture is filled in or left out.
				assert.Equal(t, len(s.pictures), pictureStarts(es), fixer.Name())
				for i := range pes {
					assert.Equal(t, trimmed[i].Header.PTS, pes[i].Header.PTS, "%s: PES %d", fixer.Name(), i)
					assert.Equal(t, trimmed[i].Header.DTS, pes[i].Header.DTS, "%s: PES %d", fixer.Name(), i)
				}
				for i := range mergedI - 1 {
					assert.Equal(t, s.pictures[i], pes[i].Payload, "%s: picture %d", fixer.Name(), i)
				}
				payload := pes[mergedI-1].Payload
				if !tc.brokenB {
					assert.True(t, bytes.HasPrefix(payload, s.pictures[mergedI-1]), "%s: the B picture stays", fixer.Name())
				}
				if !tc.brokenI {
					assert.True(t, bytes.HasSuffix(payload, survivor), "%s: the I picture stays", fixer.Name())
				}
				// The pictures behind the merged unit are the original ones,
				// except where a damaged I picture renumbers them up to the
				// next I picture, or freezes them together with the B
				// pictures behind that I picture of an open group.
				next := 2 * len(gopPattern)
				frozen := tc.brokenI && fixer.Name() == "freeze"
				for i := mergedI; i < len(pes); i++ {
					picture := i + 1
					switch {
					case frozen && picture != next && picture < next+3:
						assert.NotEqual(t, s.pictures[picture], pes[i].Payload, "%s: picture %d", fixer.Name(), picture)
					case tc.brokenI && picture < next:
					default:
						assert.Equal(t, s.pictures[picture], pes[i].Payload, "%s: picture %d", fixer.Name(), picture)
					}
				}
			}
		})
	}
}
