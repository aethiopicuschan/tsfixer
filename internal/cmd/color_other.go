//go:build !windows

package cmd

import "os"

// enableVirtualTerminal reports whether f interprets escape sequences.
// Terminals other than the Windows console interpret them without any setup.
func enableVirtualTerminal(_ *os.File) bool {
	return true
}
