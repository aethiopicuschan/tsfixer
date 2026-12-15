package cmd

import (
	"io"
	"os"
)

const (
	// ansiBoldCyan is the escape sequence that starts bold cyan text.
	ansiBoldCyan = "\x1b[1;36m"
	// ansiBoldRed is the escape sequence that starts bold red text.
	ansiBoldRed = "\x1b[1;31m"
	// ansiBoldYellow is the escape sequence that starts bold yellow text.
	ansiBoldYellow = "\x1b[1;33m"
	// ansiReset is the escape sequence that resets the text attributes.
	ansiReset = "\x1b[0m"
)

// colorDisabled is set when colored output is disabled by the --no-color flag.
var colorDisabled bool

// supportsColor reports whether escape sequences for colors can be written to w.
// Colors are disabled when w is not a terminal, such as a file or a pipe,
// when the --no-color flag is given, and when the NO_COLOR environment variable is set.
func supportsColor(w io.Writer) bool {
	if colorDisabled || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	f, ok := terminal(w)
	return ok && enableVirtualTerminal(f)
}

// terminal returns w as a file if it is a terminal rather than a file or a pipe.
func terminal(w io.Writer) (f *os.File, ok bool) {
	f, ok = w.(*os.File)
	if !ok {
		return
	}
	info, err := f.Stat()
	ok = err == nil && info.Mode()&os.ModeCharDevice != 0
	return
}
