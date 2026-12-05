package ts_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/ts"
)

func TestTimestamp(t *testing.T) {
	t.Parallel()

	const wrap = int64(1) << 33

	testcases := []struct {
		name    string
		t       ts.Timestamp
		o       ts.Timestamp
		wantSub int64
	}{
		{name: "forward", t: 3003, o: 0, wantSub: 3003},
		{name: "backward", t: 0, o: 3003, wantSub: -3003},
		{name: "equal", t: 12345, o: 12345, wantSub: 0},
		{name: "forward across the wrap", t: 1000, o: ts.Timestamp(wrap - 2003), wantSub: 3003},
		{name: "backward across the wrap", t: ts.Timestamp(wrap - 2003), o: 1000, wantSub: -3003},
		{name: "half the range is negative", t: ts.Timestamp(wrap / 2), o: 0, wantSub: -wrap / 2},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.wantSub, tc.t.Sub(tc.o))
			assert.Equal(t, tc.t, tc.o.Add(tc.wantSub))
			assert.Equal(t, tc.o, tc.t.Add(-tc.wantSub))
		})
	}
}

func TestTimestamp_Valid(t *testing.T) {
	t.Parallel()

	assert.False(t, ts.NoTimestamp.Valid())
	assert.True(t, ts.Timestamp(0).Valid())
	assert.False(t, ts.NoPCR.Valid())
	assert.True(t, ts.PCR(0).Valid())
}

func TestPCR_Sub(t *testing.T) {
	t.Parallel()

	const wrap = (int64(1) << 33) * 300

	testcases := []struct {
		name string
		p    ts.PCR
		o    ts.PCR
		want int64
	}{
		{name: "forward", p: 27000000, o: 0, want: 27000000},
		{name: "backward", p: 0, o: 27000000, want: -27000000},
		{name: "forward across the wrap", p: 100, o: ts.PCR(wrap - 200), want: 300},
		{name: "backward across the wrap", p: ts.PCR(wrap - 200), o: 100, want: -300},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.p.Sub(tc.o))
		})
	}
}
