package update

import "github.com/aethiopicuschan/tsfixer/pkg/tsferrors"

func Check(currentVersion string) (isUpdateExist bool, latestVersion string, err error) {
	// If the current version is "(devel)", it means that the application is running in development mode, and we cannot check for updates. In this case, we return an error indicating that the version is a development version.
	if currentVersion == "(devel)" {
		err = tsferrors.ErrVersionIsDevel
		return
	}

	// Get the repository URL of the current build. This URL is used to fetch the latest version of the application from the repository.
	repoURL, err := RepositoryURL()
	if err != nil {
		return
	}

	// Fetch the latest version of the application from the repository. If there is an error during this process, we return the error.
	latestVersion, err = FetchLatestVersion(repoURL)
	if err != nil {
		return
	}

	// Check if an update is available by comparing the current version with the latest version. If the latest version is newer than the current version, we set isUpdateExist to true.
	isUpdateExist = IsUpdateAvailable(currentVersion, latestVersion)
	return
}
