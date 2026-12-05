package fs

import "os"

// IsExist checks if the specified path exists.
func IsExist(path string) (exist bool) {
	_, err := os.Stat(path)
	exist = err == nil || os.IsExist(err)
	return
}
