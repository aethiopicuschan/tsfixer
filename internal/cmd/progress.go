package cmd

import (
	"fmt"
	"io"
	"strings"
	"time"
)

const (
	// progressInterval is the shortest time between two updates of the progress on a terminal.
	progressInterval = 200 * time.Millisecond
	// progressStep is the step in percent between two progress lines when the output is not a terminal.
	progressStep = 10
)

// progress shows the progress of a fix.
// On a terminal it keeps a single line up to date. Otherwise, such as in a log file,
// it writes a line for every progressStep percent, so that the log stays short.
type progress struct {
	w        io.Writer
	terminal bool
	now      func() time.Time
	start    time.Time
	last     time.Time
	step     int64
	width    int
}

// newProgress creates a progress that writes to w.
func newProgress(w io.Writer) *progress {
	_, isTerminal := terminal(w)
	return &progress{w: w, terminal: isTerminal, now: time.Now, step: -1}
}

// update shows that done of total bytes have been processed.
func (p *progress) update(done, total int64) {
	now := p.now()
	if p.start.IsZero() {
		p.start = now
	}
	percent := int64(100)
	if total > 0 {
		percent = min(done*100/total, 100)
	}
	if p.terminal {
		if done < total && now.Sub(p.last) < progressInterval {
			return
		}
		p.last = now
		p.write("\r", p.line(done, total, percent, now))
		return
	}
	if step := percent / progressStep; step > p.step {
		p.step = step
		p.write("", p.line(done, total, percent, now)+"\n")
	}
}

// finish ends the progress, so that the next message starts on a new line.
func (p *progress) finish() {
	if p.terminal && p.width > 0 {
		_, _ = io.WriteString(p.w, "\n")
		p.width = 0
	}
}

// line returns the text of the progress.
func (p *progress) line(done, total, percent int64, now time.Time) string {
	text := fmt.Sprintf("Fixing... %3d%% (%s / %s)", percent, formatBytes(done), formatBytes(total))
	if elapsed := now.Sub(p.start).Seconds(); elapsed >= 1 {
		text += fmt.Sprintf(" %s/s", formatBytes(int64(float64(done)/elapsed)))
	}
	return text
}

// write writes a progress line with the label of an informational message.
// On a terminal the rest of the previous, longer line is overwritten with spaces.
func (p *progress) write(prefix, text string) {
	label := "Info:"
	if supportsColor(p.w) {
		label = ansiBoldCyan + label + ansiReset
	}
	padding := ""
	if p.terminal {
		padding = strings.Repeat(" ", max(p.width-len(text), 0))
		p.width = len(text)
	}
	_, _ = fmt.Fprintf(p.w, "%s%s %s%s", prefix, label, text, padding)
}
