package tsferrors

import "errors"

var (
	// ErrInputFileNotFound is returned when the input file does not exist.
	ErrInputFileNotFound = errors.New("input file not found")
	// ErrOutputFileAlreadyExists is returned when the output file already exists and overwrite is not allowed.
	ErrOutputFileAlreadyExists = errors.New("output file already exists")
	// ErrSameIO is returned when the input and output paths are the same.
	ErrSameIO = errors.New("input and output paths are the same")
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
	// ErrInvalidVersion is returned when a version is not in the form of vMAJOR.MINOR.PATCH.
	ErrInvalidVersion = errors.New("invalid version")
	// ErrVersionIsDevel is returned when the version is (devel).
	ErrVersionIsDevel = errors.New("version is (devel)")
	// ErrSyncNotFound is returned when no MPEG-2 TS packet synchronization can be established.
	ErrSyncNotFound = errors.New("sync byte not found")
	// ErrUnsupportedPacketSize is returned when the input uses 192 or 204 byte packets.
	ErrUnsupportedPacketSize = errors.New("unsupported packet size")
	// ErrInvalidSection is returned when a PSI section is malformed or fails its CRC.
	ErrInvalidSection = errors.New("invalid PSI section")
	// ErrInvalidPES is returned when a PES header is malformed.
	ErrInvalidPES = errors.New("invalid PES header")
	// ErrPESTooLarge is returned when a bounded PES packet does not fit PES_packet_length.
	ErrPESTooLarge = errors.New("PES packet too large")
	// ErrInvalidEmit is returned when a handler emits units out of order or emits a foreign unit.
	ErrInvalidEmit = errors.New("invalid emit")
	// ErrUnsupportedFixer is returned when the specified fixer is not supported.
	ErrUnsupportedFixer = errors.New("unsupported fixer")
	// ErrInterrupted is returned when the processing is interrupted, for example by Ctrl+C.
	ErrInterrupted = errors.New("interrupted")
	// ErrInsufficientSpace is returned when there is not enough free space for the output file.
	ErrInsufficientSpace = errors.New("insufficient free space")
)
