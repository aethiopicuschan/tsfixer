package update

import (
	"errors"
	"net/url"
	"runtime/debug"

	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

// RepositoryURL returns the repository URL of the current build.
func RepositoryURL() (repositoryURL string, err error) {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		err = tsferrors.ErrFailedToReadBuildInfo
		return
	}
	repositoryURL, err = url.JoinPath("https://", bi.Main.Path)
	if err != nil {
		err = errors.Join(err, tsferrors.ErrInternalError)
		return
	}
	return
}
