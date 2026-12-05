//go:build windows

package cmd

import (
	"os"
	"syscall"
)

// enableVirtualTerminalProcessing is the console mode flag that makes the console interpret escape sequences.
const enableVirtualTerminalProcessing = 0x0004

var procSetConsoleMode = syscall.NewLazyDLL("kernel32.dll").NewProc("SetConsoleMode")

// enableVirtualTerminal makes the console of f interpret escape sequences
// and reports whether it succeeded. It fails if f is not a console.
func enableVirtualTerminal(f *os.File) bool {
	handle := syscall.Handle(f.Fd())
	var mode uint32
	if err := syscall.GetConsoleMode(handle, &mode); err != nil {
		return false
	}
	if mode&enableVirtualTerminalProcessing != 0 {
		return true
	}
	ret, _, _ := procSetConsoleMode.Call(uintptr(handle), uintptr(mode|enableVirtualTerminalProcessing))
	return ret != 0
}
