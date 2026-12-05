package update

import (
	originalErrors "errors"
	"net/url"
	"runtime/debug"

	"github.com/aethiopicuschan/tsfixer/pkg/errors"
)

// RepositoryURL returns the repository URL of the current build.
func RepositoryURL() (repositoryURL string, err error) {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		err = errors.ErrFailedToReadBuildInfo
		return
	}
	repositoryURL, err = url.JoinPath("https://", bi.Main.Path)
	if err != nil {
		err = originalErrors.Join(err, errors.ErrInternalError)
		return
	}
	return
}
