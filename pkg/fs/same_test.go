package fs_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fs"
)

func TestIsSameFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	a := filepath.Join(dir, "a.ts")
	b := filepath.Join(dir, "b.ts")
	link := filepath.Join(dir, "link.ts")
	assert.NoError(t, os.WriteFile(a, []byte("a"), 0o600))
	assert.NoError(t, os.WriteFile(b, []byte("a"), 0o600))
	// Links may be unavailable, for example on Windows without the privilege.
	linked := os.Symlink(a, link) == nil

	testcases := []struct {
		name string
		a    string
		b    string
		skip bool
		want bool
	}{
		{name: "same path", a: a, b: a, want: true},
		{name: "same file written differently", a: a, b: filepath.Join(dir, ".", "sub", "..", "a.ts"), want: true},
		{name: "symbolic link", a: a, b: link, skip: !linked, want: true},
		{name: "different files with the same content", a: a, b: b, want: false},
		{name: "one is missing", a: a, b: filepath.Join(dir, "missing.ts"), want: false},
		{name: "both are missing", a: filepath.Join(dir, "missing.ts"), b: filepath.Join(dir, "missing.ts"), want: false},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if tc.skip {
				t.Skip("symbolic links are not available")
			}
			assert.Equal(t, tc.want, fs.IsSameFile(tc.a, tc.b))
		})
	}
}
