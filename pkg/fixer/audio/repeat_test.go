package audio_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/audio"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
)

func TestRepeat(t *testing.T) {
	t.Parallel()

	fixer := audio.NewRepeat()
	assert.Equal(t, types.TypeAudio, fixer.Type())
	assert.Equal(t, "repeat", fixer.Name())
}
