package update_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/internal/update"
)

func TestRepositoryURLOf(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name       string
		modulePath string
		want       string
	}{
		{name: "v0 or v1", modulePath: "github.com/owner/repo", want: "https://github.com/owner/repo"},
		{name: "v2", modulePath: "github.com/owner/repo/v2", want: "https://github.com/owner/repo"},
		{name: "two digits", modulePath: "github.com/owner/repo/v10", want: "https://github.com/owner/repo"},
		{name: "v1 is no major version suffix", modulePath: "github.com/owner/v1", want: "https://github.com/owner/v1"},
		{name: "leading zero is no major version suffix", modulePath: "github.com/owner/v02", want: "https://github.com/owner/v02"},
		{name: "name that ends like a version", modulePath: "github.com/owner/repo-v2", want: "https://github.com/owner/repo-v2"},
		{name: "version in the middle", modulePath: "github.com/v2/repo", want: "https://github.com/v2/repo"},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := update.RepositoryURLOf(tc.modulePath)
			assert.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}
