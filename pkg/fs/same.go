package fs

import "os"

// IsSameFile checks if the two paths point to the same existing file,
// even if the paths are written differently or one of them is a link.
func IsSameFile(a, b string) (same bool) {
	infoA, err := os.Stat(a)
	if err != nil {
		return
	}
	infoB, err := os.Stat(b)
	if err != nil {
		return
	}
	same = os.SameFile(infoA, infoB)
	return
}
