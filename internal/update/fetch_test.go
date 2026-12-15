package update_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/internal/update"
	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

// pktLine encodes s as a pkt-line of the git protocol.
func pktLine(s string) string {
	return fmt.Sprintf("%04x%s", len(s)+4, s)
}

// advertisement builds a ref advertisement of the git protocol from ref names.
func advertisement(refs ...string) string {
	const oid = "0123456789abcdef0123456789abcdef01234567"
	var b strings.Builder
	b.WriteString(pktLine("# service=git-upload-pack\n"))
	b.WriteString("0000")
	for i, ref := range refs {
		line := oid + " " + ref
		if i == 0 {
			line += "\x00multi_ack side-band-64k"
		}
		b.WriteString(pktLine(line + "\n"))
	}
	b.WriteString("0000")
	return b.String()
}

func TestFetchLatestVersion(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name    string
		status  int
		body    string
		want    string
		wantErr error
	}{
		{
			name:   "single tag",
			status: http.StatusOK,
			body:   advertisement("HEAD", "refs/heads/main", "refs/tags/v1.0.0"),
			want:   "v1.0.0",
		},
		{
			name:   "numeric order rather than lexical order",
			status: http.StatusOK,
			body:   advertisement("HEAD", "refs/tags/v1.9.0", "refs/tags/v1.10.0", "refs/tags/v1.2.0"),
			want:   "v1.10.0",
		},
		{
			name:   "major version takes precedence",
			status: http.StatusOK,
			body:   advertisement("refs/tags/v2.0.0", "refs/tags/v1.99.99"),
			want:   "v2.0.0",
		},
		{
			name:   "annotated tag with peeled ref",
			status: http.StatusOK,
			body:   advertisement("HEAD", "refs/tags/v0.1.0", "refs/tags/v0.1.0^{}"),
			want:   "v0.1.0",
		},
		{
			name:   "v0.0.0 is a valid tag",
			status: http.StatusOK,
			body:   advertisement("refs/tags/v0.0.0"),
			want:   "v0.0.0",
		},
		{
			name:   "pre-releases and other tags are ignored",
			status: http.StatusOK,
			body:   advertisement("refs/tags/v1.0.0", "refs/tags/v2.0.0-rc.1", "refs/tags/v9.0.0+build", "refs/tags/nightly", "refs/tags/2.0.0", "refs/tags/v3.0", "refs/tags/v03.0.0"),
			want:   "v1.0.0",
		},
		{
			name:    "no tags",
			status:  http.StatusOK,
			body:    advertisement("HEAD", "refs/heads/main"),
			wantErr: tsferrors.ErrTagNotFound,
		},
		{
			name:    "empty body",
			status:  http.StatusOK,
			body:    "",
			wantErr: tsferrors.ErrTagNotFound,
		},
		{
			name:    "repository not found",
			status:  http.StatusNotFound,
			body:    "not found",
			wantErr: tsferrors.ErrFailedToFetch,
		},
		{
			name:    "malformed response",
			status:  http.StatusOK,
			body:    "<html>not a git repository</html>",
			wantErr: tsferrors.ErrFailedToFetch,
		},
		{
			name:    "truncated response",
			status:  http.StatusOK,
			body:    "00ffshort",
			wantErr: tsferrors.ErrFailedToFetch,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var gotPath, gotQuery string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			got, err := update.FetchLatestVersion(server.URL + "/owner/repo")
			assert.Equal(t, "/owner/repo/info/refs", gotPath)
			assert.Equal(t, "service=git-upload-pack", gotQuery)
			if tc.wantErr != nil {
				assert.ErrorIs(t, err, tc.wantErr)
				assert.Empty(t, got)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestFetchLatestVersion_Unreachable(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()

	got, err := update.FetchLatestVersion(server.URL + "/owner/repo")
	assert.ErrorIs(t, err, tsferrors.ErrFailedToFetch)
	assert.Empty(t, got)
}
