//go:build linux || darwin

package fs

import "syscall"

// FreeSpace returns the number of bytes available to the current user
// on the file system that contains the specified path.
func FreeSpace(path string) (free uint64, err error) {
	var stat syscall.Statfs_t
	if err = syscall.Statfs(path, &stat); err != nil {
		return
	}
	// The field types differ between the operating systems, so convert them explicitly.
	free = uint64(stat.Bavail) * uint64(stat.Bsize)
	return
}
