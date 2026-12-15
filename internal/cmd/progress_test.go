package cmd_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/internal/cmd"
)

func TestProgress(t *testing.T) {
	t.Parallel()

	const total = 1000 << 20

	testcases := []struct {
		name string
		// done holds the processed bytes of the updates, which are one second apart.
		done []int64
		want string
	}{
		{
			name: "no update",
			want: "",
		},
		{
			name: "one line for every ten percent",
			done: []int64{0, 10 << 20, 50 << 20, 99 << 20, 100 << 20, 150 << 20, 500 << 20, total},
			want: "Info: Fixing...   0% (0 B / 1000.0 MiB)\n" +
				"Info: Fixing...  10% (100.0 MiB / 1000.0 MiB) 25.0 MiB/s\n" +
				"Info: Fixing...  50% (500.0 MiB / 1000.0 MiB) 83.3 MiB/s\n" +
				"Info: Fixing... 100% (1000.0 MiB / 1000.0 MiB) 142.9 MiB/s\n",
		},
		{
			name: "finished at once",
			done: []int64{total},
			want: "Info: Fixing... 100% (1000.0 MiB / 1000.0 MiB)\n",
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// A buffer is not a terminal, so the progress is written as separate lines.
			var buf bytes.Buffer
			now := time.Unix(0, 0)
			p := cmd.NewTestProgress(&buf, func() time.Time { return now })
			for _, done := range tc.done {
				p.Update(done, total)
				now = now.Add(time.Second)
			}
			p.Finish()
			assert.Equal(t, tc.want, buf.String())
		})
	}
}

func TestProgress_EmptyInput(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	p := cmd.NewTestProgress(&buf, time.Now)
	p.Update(0, 0)
	p.Finish()
	assert.Equal(t, "Info: Fixing... 100% (0 B / 0 B)\n", buf.String())
}

func TestFormatBytes(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name string
		n    int64
		want string
	}{
		{name: "zero", n: 0, want: "0 B"},
		{name: "bytes", n: 1023, want: "1023 B"},
		{name: "kibibyte", n: 1024, want: "1.0 KiB"},
		{name: "mebibytes", n: 188 << 20, want: "188.0 MiB"},
		{name: "fraction", n: 1536 << 20, want: "1.5 GiB"},
		{name: "tebibytes", n: 2 << 40, want: "2.0 TiB"},
		{name: "largest value", n: 1<<63 - 1, want: "8.0 EiB"},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, cmd.FormatBytes(tc.n))
		})
	}
}
