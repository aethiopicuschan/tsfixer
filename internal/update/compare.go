package update

import (
	"cmp"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

// parsedVersion is a version in the form of vMAJOR.MINOR.PATCH[-PRERELEASE][+BUILD],
// following Semantic Versioning 2.0.0 with a leading "v" as Go modules use it.
type parsedVersion struct {
	// core holds the major, minor and patch numbers.
	core [3]uint64
	// prerelease holds the dot separated pre-release identifiers. It is empty for a release.
	prerelease []string
	// build reports whether the version has build metadata, such as "+dirty".
	build bool
}

// IsUpdateAvailable reports whether latestVersion should be offered as an update to currentVersion.
// If both versions are valid, it reports whether latestVersion is newer. Pre-releases and
// pseudo-versions are ordered as Semantic Versioning defines, and build metadata such as
// "+dirty" is ignored. Otherwise, such as for a build without version information,
// it reports whether they differ.
func IsUpdateAvailable(currentVersion, latestVersion string) bool {
	result, err := CompareVersion(currentVersion, latestVersion)
	if err != nil {
		return currentVersion != latestVersion
	}
	return result < 0
}

// CompareVersion compares two versions in the form of vMAJOR.MINOR.PATCH[-PRERELEASE][+BUILD].
// It returns a positive value if a is newer than b, a negative value if a is older than b,
// and zero if they have the same precedence. A pre-release is older than its release,
// and build metadata does not take part in the comparison.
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

// parseVersion parses a version in the form of vMAJOR.MINOR.PATCH[-PRERELEASE][+BUILD].
// It returns valid=false if the version is not in that form.
func parseVersion(s string) (version parsedVersion, valid bool) {
	rest, found := strings.CutPrefix(s, "v")
	if !found {
		return
	}
	// Build metadata comes last and may contain hyphens, so cut it off first.
	rest, build, hasBuild := strings.Cut(rest, "+")
	if hasBuild {
		for identifier := range strings.SplitSeq(build, ".") {
			if !isIdentifier(identifier) {
				return
			}
		}
	}
	numbers, prerelease, hasPrerelease := strings.Cut(rest, "-")
	if hasPrerelease {
		version.prerelease = strings.Split(prerelease, ".")
		for _, identifier := range version.prerelease {
			// Numeric identifiers must not have leading zeros.
			if !isIdentifier(identifier) || (isNumeric(identifier) && len(identifier) > 1 && identifier[0] == '0') {
				return
			}
		}
	}
	parts := strings.Split(numbers, ".")
	if len(parts) != len(version.core) {
		return
	}
	for i, part := range parts {
		// Reject signs, spaces and leading zeros, which are not allowed in a version.
		if !isNumeric(part) || (len(part) > 1 && part[0] == '0') {
			return
		}
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return
		}
		version.core[i] = n
	}
	version.build = hasBuild
	valid = true
	return
}

// isIdentifier reports whether s is a non-empty string of ASCII letters, digits and hyphens.
func isIdentifier(s string) bool {
	return s != "" && strings.Trim(s, "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ-") == ""
}

// isNumeric reports whether s is a non-empty string of ASCII digits.
func isNumeric(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// compareParsedVersion compares two parsed versions in the same way as CompareVersion.
func compareParsedVersion(a, b parsedVersion) (result int) {
	for i := range a.core {
		if result = cmp.Compare(a.core[i], b.core[i]); result != 0 {
			return
		}
	}
	// A version without a pre-release is newer than the same version with one.
	if len(a.prerelease) == 0 || len(b.prerelease) == 0 {
		return cmp.Compare(len(b.prerelease), len(a.prerelease))
	}
	for i := 0; i < len(a.prerelease) && i < len(b.prerelease); i++ {
		if result = compareIdentifier(a.prerelease[i], b.prerelease[i]); result != 0 {
			return
		}
	}
	// With all the leading identifiers equal, the one with more identifiers is newer.
	return cmp.Compare(len(a.prerelease), len(b.prerelease))
}

// compareIdentifier compares two pre-release identifiers. Numeric identifiers are compared
// as numbers and are older than the others, which are compared in ASCII order.
func compareIdentifier(a, b string) (result int) {
	numericA, numericB := isNumeric(a), isNumeric(b)
	switch {
	case numericA && numericB:
		// Without leading zeros, a longer number is a larger number.
		if result = cmp.Compare(len(a), len(b)); result != 0 {
			return
		}
		return strings.Compare(a, b)
	case numericA:
		return -1
	case numericB:
		return 1
	}
	return strings.Compare(a, b)
}
