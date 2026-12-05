package audio_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/audio"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
)

func TestSilence(t *testing.T) {
	t.Parallel()

	fixer := audio.NewSilence()
	assert.Equal(t, types.TypeAudio, fixer.Type())
	assert.Equal(t, "silence", fixer.Name())
}
