package fixer

import (
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/audio"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
)

// GetFixer returns a list of available fixers.
func GetFixer() []types.Fixer {
	return []types.Fixer{
		audio.NewNone(),
		video.NewNone(),
	}
}
