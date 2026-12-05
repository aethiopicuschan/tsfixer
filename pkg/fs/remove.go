package fs

import "os"

// Remove removes the specified path.
func Remove(path string) (err error) {
	err = os.Remove(path)
	return
}
