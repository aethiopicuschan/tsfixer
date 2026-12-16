package fixer_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/pkg/fixer"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer/types"
)

func TestGetFixer(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name      string
		fixerType types.Type
		fixerName string
		wantOK    bool
	}{
		{name: "video none", fixerType: types.TypeVideo, fixerName: "none", wantOK: true},
		{name: "video auto", fixerType: types.TypeVideo, fixerName: "auto", wantOK: true},
		{name: "video freeze", fixerType: types.TypeVideo, fixerName: "freeze", wantOK: true},
		{name: "video slice", fixerType: types.TypeVideo, fixerName: "slice", wantOK: true},
		{name: "video mv", fixerType: types.TypeVideo, fixerName: "mv", wantOK: true},
		{name: "video trim", fixerType: types.TypeVideo, fixerName: "trim", wantOK: true},
		{name: "audio none", fixerType: types.TypeAudio, fixerName: "none", wantOK: true},
		{name: "audio auto", fixerType: types.TypeAudio, fixerName: "auto", wantOK: true},
		{name: "audio silence", fixerType: types.TypeAudio, fixerName: "silence", wantOK: true},
		{name: "audio repeat", fixerType: types.TypeAudio, fixerName: "repeat", wantOK: true},
		{name: "audio fade", fixerType: types.TypeAudio, fixerName: "fade", wantOK: true},
		{name: "unknown video fixer", fixerType: types.TypeVideo, fixerName: "unknown"},
		{name: "unknown audio fixer", fixerType: types.TypeAudio, fixerName: "unknown"},
		{name: "empty name", fixerType: types.TypeVideo, fixerName: ""},
		{name: "case sensitive", fixerType: types.TypeAudio, fixerName: "None"},
		{name: "unknown type", fixerType: types.Type("subtitle"), fixerName: "none"},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ok, got := fixer.GetFixer(tc.fixerType, tc.fixerName)
			assert.Equal(t, tc.wantOK, ok)
			if !tc.wantOK {
				assert.Nil(t, got)
				return
			}
			if assert.NotNil(t, got) {
				assert.Equal(t, tc.fixerType, got.Type())
				assert.Equal(t, tc.fixerName, got.Name())
			}
		})
	}
}

func TestGetFixers_Description(t *testing.T) {
	t.Parallel()

	for _, f := range fixer.GetFixers() {
		t.Run(string(f.Type())+"/"+f.Name(), func(t *testing.T) {
			t.Parallel()

			// The description is shown on one line behind the name.
			description := f.Description()
			assert.NotEmpty(t, description)
			assert.NotContains(t, description, "\n")
			assert.Equal(t, strings.TrimSpace(description), description)
		})
	}
}
