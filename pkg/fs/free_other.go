//go:build !linux && !darwin && !windows

package fs

import "errors"

// FreeSpace returns the number of bytes available to the current user
// on the file system that contains the specified path.
// It is not supported on this operating system and always returns errors.ErrUnsupported.
func FreeSpace(_ string) (free uint64, err error) {
	err = errors.ErrUnsupported
	return
}
