package types

import (
	"io"
)

// Fixer is an interface that defines the methods for a fixer.
type Fixer interface {
	Type() Type
	Name() string
	Fix(input io.Reader) (output io.Reader, err error)
}
