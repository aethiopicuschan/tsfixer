package update

import (
	"errors"
	"net/url"
	"regexp"
	"runtime/debug"

	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

// majorVersionSuffix matches the suffix that the module path has from v2 on, such as "/v2".
// It is not part of the repository URL.
var majorVersionSuffix = regexp.MustCompile(`/v([2-9]|[1-9][0-9]+)$`)

// RepositoryURL returns the repository URL of the current build.
func RepositoryURL() (repositoryURL string, err error) {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		err = tsferrors.ErrFailedToReadBuildInfo
		return
	}
	return repositoryURLOf(bi.Main.Path)
}

// repositoryURLOf returns the URL of the repository that holds the module with the given path.
// The module has to be at the root of the repository.
func repositoryURLOf(modulePath string) (repositoryURL string, err error) {
	repositoryURL, err = url.JoinPath("https://", majorVersionSuffix.ReplaceAllString(modulePath, ""))
	if err != nil {
		err = errors.Join(err, tsferrors.ErrInternalError)
		return
	}
	return
}
