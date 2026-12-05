package errors

import "errors"

var (
	// ErrFailedToReadBuildInfo is returned when the build info cannot be read.
	ErrFailedToReadBuildInfo = errors.New("failed to read build info")
	// ErrInternalError is returned when an internal error occurs.
	ErrInternalError = errors.New("internal error")
)
