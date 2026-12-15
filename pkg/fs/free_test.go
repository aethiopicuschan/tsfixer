package fs_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fs"
)

func TestFreeSpace(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	testcases := []struct {
		name    string
		path    string
		wantErr bool
	}{
		{name: "existing directory", path: dir},
		{name: "missing directory", path: filepath.Join(dir, "missing"), wantErr: true},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			free, err := fs.FreeSpace(tc.path)
			if tc.wantErr {
				assert.Error(t, err)
				assert.Zero(t, free)
				return
			}
			assert.NoError(t, err)
			assert.NotZero(t, free)
		})
	}
}
