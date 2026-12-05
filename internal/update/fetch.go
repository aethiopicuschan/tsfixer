package update

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aethiopicuschan/tsfixer/pkg/tsferrors"
)

const (
	// fetchTimeout is the maximum duration of a request to the repository.
	fetchTimeout = 10 * time.Second
	// maxRefsSize is the maximum size of the ref advertisement to read.
	maxRefsSize = 8 << 20
	// tagRefPrefix is the prefix of the tag references.
	tagRefPrefix = "refs/tags/"
)

// FetchLatestVersion fetches the latest version of the repository at the given URL.
// The latest version is the highest tag in the form of vMAJOR.MINOR.PATCH, so pre-releases are ignored.
func FetchLatestVersion(repositoryURL string) (version string, err error) {
	// Ask the repository for its references in the same way as "git ls-remote".
	refsURL, err := url.JoinPath(repositoryURL, "info", "refs")
	if err != nil {
		err = errors.Join(err, tsferrors.ErrInternalError)
		return
	}
	client := &http.Client{Timeout: fetchTimeout}
	resp, err := client.Get(refsURL + "?service=git-upload-pack")
	if err != nil {
		err = errors.Join(err, tsferrors.ErrFailedToFetch)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		err = errors.Join(fmt.Errorf("unexpected status: %s", resp.Status), tsferrors.ErrFailedToFetch)
		return
	}

	// Pick the highest version from the advertised tags.
	var latest [3]uint64
	reader := bufio.NewReader(io.LimitReader(resp.Body, maxRefsSize))
	for {
		var line string
		var ok bool
		line, ok, err = readPktLine(reader)
		if err != nil {
			err = errors.Join(err, tsferrors.ErrFailedToFetch)
			return
		}
		if !ok {
			break
		}
		name, v, valid := parseTagRef(line)
		if !valid {
			continue
		}
		if version == "" || compareVersion(v, latest) > 0 {
			version, latest = name, v
		}
	}
	if version == "" {
		err = tsferrors.ErrTagNotFound
		return
	}
	return
}

// readPktLine reads a pkt-line of the git protocol from r.
// It returns ok=false at the end of the stream. Flush packets are returned as empty lines.
func readPktLine(r *bufio.Reader) (line string, ok bool, err error) {
	var header [4]byte
	if _, err = io.ReadFull(r, header[:]); err != nil {
		if errors.Is(err, io.EOF) {
			err = nil
		}
		return
	}
	size, err := strconv.ParseUint(string(header[:]), 16, 16)
	if err != nil {
		return
	}
	ok = true
	// Sizes below the header length are special packets such as flush, which carry no payload.
	if size <= uint64(len(header)) {
		return
	}
	payload := make([]byte, size-uint64(len(header)))
	if _, err = io.ReadFull(r, payload); err != nil {
		return
	}
	line = string(payload)
	return
}

// parseTagRef extracts the tag name and its version from a line of the ref advertisement.
// It returns valid=false if the line is not a tag in the form of vMAJOR.MINOR.PATCH.
func parseTagRef(line string) (name string, version [3]uint64, valid bool) {
	// A line looks like "<object id> <ref name>", optionally followed by NUL and capabilities.
	line, _, _ = strings.Cut(line, "\x00")
	_, ref, found := strings.Cut(strings.TrimRight(line, "\n"), " ")
	if !found {
		return
	}
	// Peeled tags ("<ref name>^{}") are duplicates of annotated tags.
	name, found = strings.CutPrefix(ref, tagRefPrefix)
	if !found || strings.HasSuffix(name, "^{}") {
		return
	}
	numbers, found := strings.CutPrefix(name, "v")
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

// compareVersion compares two versions and returns a positive value if a is newer than b,
// a negative value if a is older than b, and zero if they are the same.
func compareVersion(a, b [3]uint64) (result int) {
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
