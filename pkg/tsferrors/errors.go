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
)
