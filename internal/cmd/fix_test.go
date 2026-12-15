package cmd_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/internal/cmd"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

// errFix is the error returned by failingFixer.
var errFix = errors.New("fix failed")

// failingFixer is a fixer that fails either when it is applied or while its output is read.
type failingFixer struct {
	onFix bool
}

func (f *failingFixer) Type() types.Type { return types.TypeVideo }

func (f *failingFixer) Name() string { return "failing" }

func (f *failingFixer) Description() string { return "failing for tests" }

func (f *failingFixer) Fix(input io.Reader) (output io.Reader, err error) {
	if f.onFix {
		err = errFix
		return
	}
	// Deliver some bytes before failing, so that a partial output would be written.
	output = io.MultiReader(io.LimitReader(input, 4), &failingReader{})
	return
}

// failingReader is a reader that always fails.
type failingReader struct{}

func (f *failingReader) Read(_ []byte) (n int, err error) {
	err = errFix
	return
}

// packets returns n null packets of a transport stream, which every fixer passes through.
func packets(n int) []byte {
	packet := make([]byte, 188)
	packet[0], packet[1], packet[2], packet[3] = 0x47, 0x1F, 0xFF, 0x10
	return bytes.Repeat(packet, n)
}

func TestFixFile(t *testing.T) {
	t.Parallel()

	_, videoNone := fixer.GetFixer(types.TypeVideo, "none")
	_, audioNone := fixer.GetFixer(types.TypeAudio, "none")
	_, freeze := fixer.GetFixer(types.TypeVideo, "freeze")
	_, silence := fixer.GetFixer(types.TypeAudio, "silence")

	testcases := []struct {
		name     string
		input    []byte
		existing []byte // content of the output file before the fix (nil if it does not exist)
		fixers   []types.Fixer
		want     []byte
		wantErr  error
	}{
		{name: "no fixers", input: packets(10), want: packets(10)},
		{name: "none fixers", input: packets(10), fixers: []types.Fixer{videoNone, audioNone}, want: packets(10)},
		{name: "stream fixers pass an undamaged stream through", input: packets(1000), fixers: []types.Fixer{freeze, silence}, want: packets(1000)},
		{name: "empty input", input: []byte{}, fixers: []types.Fixer{videoNone, audioNone}, want: []byte{}},
		{name: "existing output is replaced", input: packets(10), existing: []byte("old"), fixers: []types.Fixer{videoNone, audioNone}, want: packets(10)},
		{name: "failure when applying a fixer", input: packets(10), fixers: []types.Fixer{&failingFixer{onFix: true}}, wantErr: errFix},
		{name: "failure while reading keeps no partial output", input: packets(10), fixers: []types.Fixer{&failingFixer{}}, wantErr: tsferrors.ErrFailedToRead},
		{name: "failure keeps the existing output", input: packets(10), existing: []byte("old"), fixers: []types.Fixer{&failingFixer{}}, wantErr: tsferrors.ErrFailedToRead},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			inputPath := filepath.Join(dir, "input.ts")
			outputPath := filepath.Join(dir, "output.ts")
			assert.NoError(t, os.WriteFile(inputPath, tc.input, 0o600))
			if tc.existing != nil {
				assert.NoError(t, os.WriteFile(outputPath, tc.existing, 0o600))
			}

			written, err := cmd.FixFile(t.Context(), cmd.FixParams{InputPath: inputPath, OutputPath: outputPath, Fixers: tc.fixers})

			// Whatever happens, the input is untouched and no temporary file is left behind.
			input, readErr := os.ReadFile(inputPath)
			assert.NoError(t, readErr)
			assert.Equal(t, tc.input, input)
			entries, readErr := os.ReadDir(dir)
			assert.NoError(t, readErr)
			for _, entry := range entries {
				assert.Contains(t, []string{"input.ts", "output.ts"}, entry.Name())
			}

			if tc.wantErr != nil {
				assert.ErrorIs(t, err, tc.wantErr)
				output, readErr := os.ReadFile(outputPath)
				if tc.existing == nil {
					assert.ErrorIs(t, readErr, os.ErrNotExist)
				} else {
					assert.NoError(t, readErr)
					assert.Equal(t, tc.existing, output)
				}
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, int64(len(tc.want)), written)
			output, readErr := os.ReadFile(outputPath)
			assert.NoError(t, readErr)
			assert.Equal(t, tc.want, output)
		})
	}
}

func TestFixFile_InvalidPath(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name    string
		input   string // relative to the temporary directory
		output  string
		wantErr error
	}{
		{name: "missing input", input: "missing.ts", output: "output.ts", wantErr: tsferrors.ErrFailedToRead},
		{name: "missing output directory", input: "input.ts", output: filepath.Join("missing", "output.ts"), wantErr: tsferrors.ErrFailedToWrite},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			assert.NoError(t, os.WriteFile(filepath.Join(dir, "input.ts"), packets(1), 0o600))

			_, err := cmd.FixFile(t.Context(), cmd.FixParams{InputPath: filepath.Join(dir, tc.input), OutputPath: filepath.Join(dir, tc.output)})
			assert.ErrorIs(t, err, tc.wantErr)
		})
	}
}

func TestFixFile_Interrupted(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name string
		// cancelAt is the number of input bytes after which the context is cancelled (0 means before the start).
		cancelAt int64
		existing []byte
	}{
		{name: "before the start", cancelAt: 0},
		{name: "in the middle", cancelAt: 1},
		{name: "in the middle with an existing output", cancelAt: 1, existing: []byte("old")},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			inputPath := filepath.Join(dir, "input.ts")
			outputPath := filepath.Join(dir, "output.ts")
			// The input is larger than the read buffer, so that it takes several reads.
			assert.NoError(t, os.WriteFile(inputPath, packets(60000), 0o600))
			if tc.existing != nil {
				assert.NoError(t, os.WriteFile(outputPath, tc.existing, 0o600))
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancelAt == 0 {
				cancel()
			}
			_, err := cmd.FixFile(ctx, cmd.FixParams{
				InputPath:  inputPath,
				OutputPath: outputPath,
				OnProgress: func(done, _ int64) {
					if done >= tc.cancelAt {
						cancel()
					}
				},
			})
			assert.ErrorIs(t, err, tsferrors.ErrInterrupted)

			// Neither a partial output nor a temporary file is left behind.
			entries, readErr := os.ReadDir(dir)
			assert.NoError(t, readErr)
			for _, entry := range entries {
				assert.Contains(t, []string{"input.ts", "output.ts"}, entry.Name())
			}
			output, readErr := os.ReadFile(outputPath)
			if tc.existing == nil {
				assert.ErrorIs(t, readErr, os.ErrNotExist)
			} else {
				assert.NoError(t, readErr)
				assert.Equal(t, tc.existing, output)
			}
		})
	}
}

func TestFixFile_FreeSpace(t *testing.T) {
	t.Parallel()

	const inputPackets = 100
	inputSize := uint64(inputPackets * 188)

	testcases := []struct {
		name      string
		freeSpace func(dir string) (free uint64, err error)
		wantErr   error
	}{
		{name: "not checked", freeSpace: nil},
		{name: "plenty of space", freeSpace: func(string) (uint64, error) { return 1 << 40, nil }},
		{name: "exactly enough space", freeSpace: func(string) (uint64, error) { return inputSize + inputSize/100 + 16<<20, nil }},
		{name: "one byte short", freeSpace: func(string) (uint64, error) { return inputSize + inputSize/100 + 16<<20 - 1, nil }, wantErr: tsferrors.ErrInsufficientSpace},
		{name: "no space", freeSpace: func(string) (uint64, error) { return 0, nil }, wantErr: tsferrors.ErrInsufficientSpace},
		{name: "unknown space is not an error", freeSpace: func(string) (uint64, error) { return 0, errors.ErrUnsupported }},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			inputPath := filepath.Join(dir, "input.ts")
			outputPath := filepath.Join(dir, "output.ts")
			assert.NoError(t, os.WriteFile(inputPath, packets(inputPackets), 0o600))

			var checked string
			params := cmd.FixParams{InputPath: inputPath, OutputPath: outputPath}
			if tc.freeSpace != nil {
				params.FreeSpace = func(d string) (uint64, error) {
					checked = d
					return tc.freeSpace(d)
				}
			}
			_, err := cmd.FixFile(t.Context(), params)
			if tc.freeSpace != nil {
				// The space is checked where the output is written.
				assert.Equal(t, dir, checked)
			}
			if tc.wantErr != nil {
				assert.ErrorIs(t, err, tc.wantErr)
				_, statErr := os.Stat(outputPath)
				assert.ErrorIs(t, statErr, os.ErrNotExist)
				return
			}
			assert.NoError(t, err)
			output, readErr := os.ReadFile(outputPath)
			assert.NoError(t, readErr)
			assert.Equal(t, packets(inputPackets), output)
		})
	}
}

func TestFixFile_Progress(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	inputPath := filepath.Join(dir, "input.ts")
	input := packets(60000)
	assert.NoError(t, os.WriteFile(inputPath, input, 0o600))

	var calls int
	var last int64
	_, err := cmd.FixFile(t.Context(), cmd.FixParams{
		InputPath:  inputPath,
		OutputPath: filepath.Join(dir, "output.ts"),
		OnProgress: func(done, total int64) {
			calls++
			assert.Equal(t, int64(len(input)), total)
			assert.GreaterOrEqual(t, done, last)
			last = done
		},
	})
	assert.NoError(t, err)
	assert.Greater(t, calls, 1)
	assert.Equal(t, int64(len(input)), last)
}
