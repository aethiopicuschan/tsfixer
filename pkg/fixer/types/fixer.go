package types

import (
	"io"
)

// Fixer is an interface that defines the methods for a fixer.
type Fixer interface {
	// Type returns the medium the fixer conceals.
	Type() Type
	// Name returns the name that selects the fixer, such as on the command line.
	Name() string
	// Description returns a short explanation of what the fixer does, to show it to the user.
	Description() string
	// Fix returns the transport stream read from input with the damage concealed.
	Fix(input io.Reader) (output io.Reader, err error)
}
