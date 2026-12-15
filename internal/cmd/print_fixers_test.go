package cmd_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/internal/cmd"
	"github.com/aethiopicuschan/tsfixer/pkg/fixer"
)

func TestPrintFixers(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	assert.NoError(t, cmd.PrintFixers(&buf))
	output := buf.String()
	lines := strings.Split(strings.TrimRight(output, "\n"), "\n")

	// Every fixer is listed with its description under the heading of its type,
	// and all the descriptions start in the same column.
	assert.Equal(t, "List of supported fixers:", lines[0])
	assert.Less(t, strings.Index(output, "\nvideo:\n"), strings.Index(output, "\naudio:\n"))
	column := -1
	for _, f := range fixer.GetFixers() {
		t.Run(string(f.Type())+"/"+f.Name(), func(t *testing.T) {
			heading := strings.Index(output, "\n"+string(f.Type())+":\n")
			found := false
			for _, line := range strings.Split(output[heading:], "\n")[2:] {
				if line == "" {
					break
				}
				if strings.HasPrefix(line, "  "+f.Name()+" ") {
					found = true
					assert.True(t, strings.HasSuffix(line, "  "+f.Description()))
					at := strings.Index(line, f.Description())
					if column < 0 {
						column = at
					}
					assert.Equal(t, column, at)
				}
			}
			assert.True(t, found)
		})
	}
}
