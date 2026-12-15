package video_test

import (
	"bytes"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
	"github.com/aethiopicuschan/tsfixer/pkg/ts/tstest"
)

func TestTrim(t *testing.T) {
	t.Parallel()

	fixer := video.NewTrim()
	assert.Equal(t, types.TypeVideo, fixer.Type())
	assert.Equal(t, "trim", fixer.Name())
}

func TestTrim_Fix(t *testing.T) {
	t.Parallel()

	for _, tc := range scenarios {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := tc.stream()
			damaged := tc.damage(s)
			out := fix(t, video.NewTrim(), damaged)
			checkStream(t, damaged, out, 0)
			// Trimming never adds a packet.
			assert.Len(t, out, len(damaged))

			seen := []int{}
			for _, u := range videoUnits(t, out) {
				index := pictureIndex(u)
				seen = append(seen, index)
				assert.False(t, u.Damaged())
				rows, rewritten := tc.remaining[index]
				if tc.cut != 0 && index == tc.cut {
					assert.Less(t, len(u.Payload), len(s.pictures[index]))
					assert.True(t, bytes.HasPrefix(s.pictures[index], u.Payload))
					continue
				}
				if !rewritten {
					assert.Equal(t, s.pictures[index], u.Payload, "picture %d", index)
					continue
				}
				checkTrimmed(t, s.pictures[index], u.Payload, rows)
				// A decoder that gets one picture at a time needs the end
				// of the last slice marked, unless it is in the last row.
				stuffing := 0
				if rows[len(rows)-1] != testMBHeight {
					stuffing = video.TrimStuffing
				}
				assert.True(t, bytes.HasSuffix(u.Payload, make([]byte, stuffing)))
			}
			want := []int{}
			for index := range s.pictures {
				_, synthesized := tc.synthesized[index]
				_, remains := tc.remaining[index]
				if !slices.Contains(tc.removed, index) && (remains || !synthesized) {
					want = append(want, index)
				}
			}
			assert.Equal(t, want, seen)
		})
	}
}

func TestTrim_Stuffing(t *testing.T) {
	t.Parallel()

	// The slices of picture 6 are longer than the 18 packets they get, so
	// no zero stuffing separates them, as in a broadcast.
	const picture = 6

	testcases := []struct {
		name string
		// from and to delimit the packets of the picture that are lost.
		from     int
		to       int
		wantRows []int
		// wantStuffing reports that zero bytes have to end the picture.
		wantStuffing bool
	}{
		{
			name:         "tail of the picture",
			from:         100,
			to:           -1,
			wantRows:     rowRange(1, 5),
			wantStuffing: true,
		},
		{
			name:     "middle of the picture",
			from:     100,
			to:       150,
			wantRows: append(rowRange(1, 5), rowRange(10, 16)...),
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := buildStream(respecOne(picture, func(spec *frameSpec) {
				spec.fat = true
			}), 18)
			to := s.first[picture] + tc.to
			if tc.to < 0 {
				// Up to the PCR packet in front of the next picture.
				to = s.first[picture+1] - 3
			}
			damaged := tstest.DropRange(s.data, s.first[picture]+tc.from, to)
			out := fix(t, video.NewTrim(), damaged)
			checkStream(t, damaged, out, 0)
			units := videoUnits(t, out)
			if !assert.Len(t, units, len(s.pictures)) {
				return
			}
			got := units[picture].Payload
			checkTrimmed(t, s.pictures[picture], got, tc.wantRows)
			last := sliceBytes(s.pictures[picture], tc.wantRows[len(tc.wantRows)-1])
			if tc.wantStuffing {
				assert.True(t, bytes.HasSuffix(got, append(slices.Clone(last), make([]byte, video.TrimStuffing)...)))
				return
			}
			// Behind the last row nothing is added.
			assert.True(t, bytes.HasSuffix(got, last))
			assert.True(t, string(out) == string(fix(t, video.NewTrim(), out)), "the second pass changed the stream")
		})
	}
}
