//go:build windows

package fs

import (
	"syscall"
	"unsafe"
)

var procGetDiskFreeSpaceEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

// FreeSpace returns the number of bytes available to the current user
// on the file system that contains the specified path.
func FreeSpace(path string) (free uint64, err error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return
	}
	ret, _, callErr := procGetDiskFreeSpaceEx.Call(
		uintptr(unsafe.Pointer(name)),
		uintptr(unsafe.Pointer(&free)),
		0,
		0,
	)
	if ret == 0 {
		free = 0
		err = callErr
	}
	return
}
