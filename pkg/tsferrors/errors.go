package tsferrors

import "errors"

var (
	// ErrFailedToReadBuildInfo is returned when the build info cannot be read.
	ErrFailedToReadBuildInfo = errors.New("failed to read build info")
	// ErrFailedToWrite is returned when writing fails.
	ErrFailedToWrite = errors.New("failed to write")
	// ErrFailedToRead is returned when reading fails.
	ErrFailedToRead = errors.New("failed to read")
	// ErrInternalError is returned when an internal error occurs.
	ErrInternalError = errors.New("internal error")
	// ErrFailedToFetch is returned when fetching fails.
	ErrFailedToFetch = errors.New("failed to fetch")
	// ErrTagNotFound is returned when no version tag is found in the repository.
	ErrTagNotFound = errors.New("tag not found")
)
