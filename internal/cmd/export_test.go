package cmd

import (
	"io"
	"time"
)

// FixParams exports fixParams for the tests in the cmd_test package.
type FixParams = fixParams

// Progress exports progress for the tests in the cmd_test package.
type Progress = progress

// NewTestProgress creates a progress that writes to w and reads the time from now.
func NewTestProgress(w io.Writer, now func() time.Time) *Progress {
	p := newProgress(w)
	p.now = now
	return p
}

// Update exports progress.update.
func (p *Progress) Update(done, total int64) { p.update(done, total) }

// Finish exports progress.finish.
func (p *Progress) Finish() { p.finish() }

// Export unexported identifiers for the tests in the cmd_test package.
var (
	FormatBytes = formatBytes
	PrintFixers = printFixers
	PrintInfo   = printInfo
	FixFile     = fixFile
	PrintWarn   = printWarn
	PrintError  = printError
)
