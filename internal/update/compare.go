package update

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

// IsUpdateAvailable reports whether latestVersion should be offered as an update to currentVersion.
// If both versions are in the form of vMAJOR.MINOR.PATCH, it reports whether latestVersion is newer.
// Otherwise, such as for a build from an untagged commit, it reports whether they differ.
func IsUpdateAvailable(currentVersion, latestVersion string) bool {
	result, err := CompareVersion(currentVersion, latestVersion)
	if err != nil {
		return currentVersion != latestVersion
	}
	return result < 0
}

// CompareVersion compares two versions in the form of vMAJOR.MINOR.PATCH.
// It returns a positive value if a is newer than b, a negative value if a is older than b,
// and zero if they are the same.
func CompareVersion(a, b string) (result int, err error) {
	parsedA, valid := parseVersion(a)
	if !valid {
		err = errors.Join(fmt.Errorf("%q", a), tsferrors.ErrInvalidVersion)
		return
	}
	parsedB, valid := parseVersion(b)
	if !valid {
		err = errors.Join(fmt.Errorf("%q", b), tsferrors.ErrInvalidVersion)
		return
	}
	result = compareParsedVersion(parsedA, parsedB)
	return
}

// parseVersion parses a version in the form of vMAJOR.MINOR.PATCH.
// It returns valid=false if the version is not in that form.
func parseVersion(s string) (version [3]uint64, valid bool) {
	numbers, found := strings.CutPrefix(s, "v")
	if !found {
		return
	}
	parts := strings.Split(numbers, ".")
	if len(parts) != len(version) {
		return
	}
	for i, part := range parts {
		// Reject signs, spaces and leading zeros, which are not allowed in a version.
		if part == "" || (len(part) > 1 && part[0] == '0') || strings.Trim(part, "0123456789") != "" {
			return
		}
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return
		}
		version[i] = n
	}
	valid = true
	return
}

// compareParsedVersion compares two parsed versions in the same way as CompareVersion.
func compareParsedVersion(a, b [3]uint64) (result int) {
	for i := range a {
		if a[i] > b[i] {
			return 1
		}
		if a[i] < b[i] {
			return -1
		}
	}
	return
}
