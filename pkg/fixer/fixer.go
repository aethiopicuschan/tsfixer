package fixer

import (
	"io"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/audio"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
)

// Fixer is an interface that defines the methods for a fixer.
type Fixer interface {
	Type() types.Type
	Name() string
	Fix(input io.Reader) (output io.Reader, err error)
}

// GetFixer returns a list of available fixers.
func GetFixer() []Fixer {
	return []Fixer{
		audio.NewNone(),
		video.NewNone(),
	}
}
