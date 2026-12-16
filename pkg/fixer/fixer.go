package fixer

import (
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/audio"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
)

// GetFixers returns a list of available fixers.
func GetFixers() []types.Fixer {
	return []types.Fixer{
		audio.NewAuto(),
		audio.NewFade(),
		audio.NewRepeat(),
		audio.NewSilence(),
		audio.NewNone(),
		video.NewAuto(),
		video.NewFreeze(),
		video.NewSlice(),
		video.NewMV(),
		video.NewTrim(),
		video.NewNone(),
	}
}

// GetFixer returns the fixer of the given type and name.
func GetFixer(t types.Type, name string) (ok bool, fixer types.Fixer) {
	for _, f := range GetFixers() {
		if f.Type() == t && f.Name() == name {
			ok = true
			fixer = f
			return
		}
	}
	return
}
