package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

const (
	// ioBufferSize is the size of the buffers used to read the input and to write the output.
	ioBufferSize = 4 << 20
	// spaceMargin is the free space required in addition to the size of the input.
	// A fixed output is at most slightly larger than its input.
	spaceMargin = 16 << 20
)

// fixParams describes a run of fixFile.
type fixParams struct {
	// InputPath is the path of the file to fix.
	InputPath string
	// OutputPath is the path the fixed file is written to.
	OutputPath string
	// Fixers are the fixers to apply.
	Fixers []types.Fixer
	// OnProgress is called with the number of input bytes read so far and the size of the input.
	// It may be nil.
	OnProgress func(done, total int64)
	// FreeSpace returns the free space of the file system that contains a directory.
	// If it is nil or fails, the free space is not checked.
	FreeSpace func(dir string) (free uint64, err error)
}

// fixFile applies the fixers to the input file and writes the result to the output file.
// The result is written to a temporary file in the directory of the output file first and moved
// to the output path only after everything succeeded, so that a failure or an interruption
// neither leaves a broken output file nor damages a file that already exists at the output path.
// It stops with tsferrors.ErrInterrupted when ctx is cancelled.
func fixFile(ctx context.Context, params fixParams) (written int64, err error) {
	input, err := os.Open(params.InputPath)
	if err != nil {
		err = errors.Join(err, tsferrors.ErrFailedToRead)
		return
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil {
		err = errors.Join(err, tsferrors.ErrFailedToRead)
		return
	}
	total := info.Size()

	// Make sure that the output fits before spending time on it.
	dir := filepath.Dir(params.OutputPath)
	if params.FreeSpace != nil {
		if free, spaceErr := params.FreeSpace(dir); spaceErr == nil {
			if required := uint64(total) + uint64(total)/100 + spaceMargin; free < required {
				err = fmt.Errorf("%w: %s required, %s available", tsferrors.ErrInsufficientSpace, formatBytes(int64(required)), formatBytes(int64(min(free, 1<<62))))
				return
			}
		}
	}

	source := &progressReader{ctx: ctx, r: input, total: total, onProgress: params.OnProgress}
	fixed, err := fixer.Fix(bufio.NewReaderSize(source, ioBufferSize), params.Fixers...)
	if err != nil {
		return
	}

	temp, err := os.CreateTemp(dir, filepath.Base(params.OutputPath)+".*.tmp")
	if err != nil {
		err = errors.Join(err, tsferrors.ErrFailedToWrite)
		return
	}
	// Remove the temporary file unless it has been moved to the output path.
	defer func() {
		if err != nil {
			_ = temp.Close()
			_ = os.Remove(temp.Name())
		}
	}()

	// Remember whether a failure of the copy comes from the output, to report it as such.
	output := &trackingWriter{w: bufio.NewWriterSize(temp, ioBufferSize)}
	if written, err = io.Copy(output, fixed); err != nil {
		switch {
		case ctx.Err() != nil:
			err = tsferrors.ErrInterrupted
		case output.err != nil:
			err = errors.Join(err, tsferrors.ErrFailedToWrite)
		default:
			err = errors.Join(err, tsferrors.ErrFailedToRead)
		}
		return
	}
	if err = output.w.Flush(); err == nil {
		err = temp.Close()
	}
	// Do not replace the output if the interruption came in at the very end.
	if err == nil && ctx.Err() != nil {
		err = tsferrors.ErrInterrupted
		return
	}
	if err == nil {
		err = os.Rename(temp.Name(), params.OutputPath)
	}
	if err != nil {
		err = errors.Join(err, tsferrors.ErrFailedToWrite)
		return
	}
	return
}

// progressReader is a reader that reports how much has been read and stops when its context is cancelled.
type progressReader struct {
	ctx        context.Context
	r          io.Reader
	done       int64
	total      int64
	onProgress func(done, total int64)
}

// Read reads from the underlying reader.
func (p *progressReader) Read(b []byte) (n int, err error) {
	if err = p.ctx.Err(); err != nil {
		return
	}
	n, err = p.r.Read(b)
	p.done += int64(n)
	if p.onProgress != nil && (n > 0 || err == io.EOF) {
		p.onProgress(p.done, p.total)
	}
	return
}

// trackingWriter is a writer that remembers the first error of the underlying writer.
type trackingWriter struct {
	w   *bufio.Writer
	err error
}

// Write writes p to the underlying writer.
func (t *trackingWriter) Write(p []byte) (n int, err error) {
	n, err = t.w.Write(p)
	if err != nil && t.err == nil {
		t.err = err
	}
	return
}

// formatBytes formats a number of bytes with a binary unit, such as "1.5 GiB".
func formatBytes(n int64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	value := float64(n)
	unit := 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	if unit == 0 {
		return fmt.Sprintf("%d %s", n, units[unit])
	}
	return fmt.Sprintf("%.1f %s", value, units[unit])
}
