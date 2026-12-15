package video_test

import (
	"io"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
	"github.com/aethiopicuschan/tsfixer/pkg/ts"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

func TestTransform(t *testing.T) {
	t.Parallel()

	// extra returns a PES packet that holds a synthesized picture.
	extra := func(index int) (pes ts.PES) {
		pes = ts.PES{
			Header: videoHeader(100+index, video.PictureTypeP),
			Payload: video.AppendRepeatPicture(nil, video.RepeatPicture{
				TemporalReference: index,
				CodingType:        video.PictureTypeP,
				Extension:         testExtension(video.PictureTypeP, video.StructureFrame),
				MBWidth:           testMBWidth,
				MBHeight:          testMBHeight,
			}),
		}
		return
	}

	testcases := []struct {
		name    string
		replace map[int]ts.PES
		ahead   map[int]ts.PES
		behind  map[int]ts.PES
		// want lists the decode order index of the pictures of the output;
		// the added ones count from 100.
		want []int
	}{
		{
			name: "every unit kept",
			want: []int{0, 1, 2, 3, 4, 5},
		},
		{
			name:   "packets behind a kept unit",
			behind: map[int]ts.PES{2: extra(7)},
			want:   []int{0, 1, 2, 107, 3, 4, 5},
		},
		{
			name:    "packets behind a replaced unit",
			replace: map[int]ts.PES{3: extra(8)},
			behind:  map[int]ts.PES{3: extra(9)},
			want:    []int{0, 1, 2, 108, 109, 4, 5},
		},
		{
			name:  "packets ahead of a kept unit",
			ahead: map[int]ts.PES{2: extra(6)},
			want:  []int{0, 1, 106, 2, 3, 4, 5},
		},
		{
			name:    "packets ahead of and behind a replaced unit",
			replace: map[int]ts.PES{0: extra(2)},
			ahead:   map[int]ts.PES{0: extra(1)},
			behind:  map[int]ts.PES{0: extra(3)},
			want:    []int{101, 102, 103, 1, 2, 3, 4, 5},
		},
		{
			name:   "packets behind the last unit",
			behind: map[int]ts.PES{5: extra(1)},
			want:   []int{0, 1, 2, 3, 4, 5, 101},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := buildStream(gops(1), 1)
			out, err := io.ReadAll(video.TransformBehind(bytesReader(s.data), tc.replace, tc.ahead, tc.behind))
			assert.NoError(t, err)
			checkStream(t, s.data, out, 0)
			got := []int{}
			for _, u := range videoUnits(t, out) {
				index := pictureIndex(u)
				got = append(got, index)
				switch {
				case index >= 100:
					assert.Equal(t, extra(index-100).Payload, u.Payload)
				default:
					assert.Equal(t, s.pictures[index], u.Payload)
				}
			}
			assert.Equal(t, tc.want, got)
			if tc.replace == nil && tc.ahead == nil && tc.behind == nil {
				assert.Equal(t, s.data, out)
			}
			assert.Empty(t, tstest.ContinuityErrors(out))
		})
	}
}
