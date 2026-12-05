package update_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/internal/update"
	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

func TestCompareVersion(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name    string
		a       string
		b       string
		want    int
		wantErr error
	}{
		{name: "same", a: "v1.2.3", b: "v1.2.3", want: 0},
		{name: "zero", a: "v0.0.0", b: "v0.0.0", want: 0},
		{name: "newer patch", a: "v1.2.4", b: "v1.2.3", want: 1},
		{name: "older patch", a: "v1.2.3", b: "v1.2.4", want: -1},
		{name: "newer minor", a: "v1.3.0", b: "v1.2.9", want: 1},
		{name: "older minor", a: "v1.2.9", b: "v1.3.0", want: -1},
		{name: "newer major", a: "v2.0.0", b: "v1.99.99", want: 1},
		{name: "older major", a: "v1.99.99", b: "v2.0.0", want: -1},
		{name: "numeric order rather than lexical order", a: "v1.10.0", b: "v1.9.0", want: 1},
		{name: "large numbers", a: "v18446744073709551615.0.0", b: "v18446744073709551614.0.0", want: 1},
		{name: "invalid a", a: "unknown", b: "v1.0.0", wantErr: tsferrors.ErrInvalidVersion},
		{name: "invalid b", a: "v1.0.0", b: "(devel)", wantErr: tsferrors.ErrInvalidVersion},
		{name: "empty", a: "", b: "v1.0.0", wantErr: tsferrors.ErrInvalidVersion},
		{name: "without prefix", a: "1.0.0", b: "v1.0.0", wantErr: tsferrors.ErrInvalidVersion},
		{name: "two components", a: "v1.0", b: "v1.0.0", wantErr: tsferrors.ErrInvalidVersion},
		{name: "four components", a: "v1.0.0.0", b: "v1.0.0", wantErr: tsferrors.ErrInvalidVersion},
		{name: "empty component", a: "v1..0", b: "v1.0.0", wantErr: tsferrors.ErrInvalidVersion},
		{name: "leading zero", a: "v01.0.0", b: "v1.0.0", wantErr: tsferrors.ErrInvalidVersion},
		{name: "negative", a: "v1.-1.0", b: "v1.0.0", wantErr: tsferrors.ErrInvalidVersion},
		{name: "pre-release", a: "v1.0.0-rc.1", b: "v1.0.0", wantErr: tsferrors.ErrInvalidVersion},
		{name: "pseudo-version", a: "v0.0.0-20261205000000-0123456789ab", b: "v1.0.0", wantErr: tsferrors.ErrInvalidVersion},
		{name: "overflow", a: "v18446744073709551616.0.0", b: "v1.0.0", wantErr: tsferrors.ErrInvalidVersion},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := update.CompareVersion(tc.a, tc.b)
			if tc.wantErr != nil {
				assert.ErrorIs(t, err, tc.wantErr)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestIsUpdateAvailable(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name    string
		current string
		latest  string
		want    bool
	}{
		{name: "latest is newer", current: "v1.0.0", latest: "v1.0.1", want: true},
		{name: "same", current: "v1.0.0", latest: "v1.0.0", want: false},
		{name: "current is newer", current: "v1.1.0", latest: "v1.0.9", want: false},
		{name: "pseudo-version", current: "v0.0.0-20261205000000-0123456789ab", latest: "v1.0.0", want: true},
		{name: "pre-release", current: "v1.0.0-rc.1", latest: "v1.0.0", want: true},
		{name: "unknown current", current: "unknown", latest: "v1.0.0", want: true},
		{name: "development build", current: "(devel)", latest: "v1.0.0", want: true},
		{name: "same invalid versions", current: "unknown", latest: "unknown", want: false},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, update.IsUpdateAvailable(tc.current, tc.latest))
		})
	}
}
