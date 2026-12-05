package video_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/video"
)

func TestSlice(t *testing.T) {
	t.Parallel()

	fixer := video.NewSlice()
	assert.Equal(t, types.TypeVideo, fixer.Type())
	assert.Equal(t, "slice", fixer.Name())
}

func TestSlice_Fix(t *testing.T) {
	t.Parallel()

	for _, tc := range slices.Concat(scenarios, freezeScenarios) {
		if tc.freezeOnly {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			whole := tc.slice
			if tc.frozen {
				whole = tc.freeze
			}
			checkConcealed(t, tc, video.NewSlice(), whole, true)
		})
	}
}
