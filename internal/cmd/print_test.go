package cmd_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aethiopicuschan/tsfixer/internal/cmd"
)

func TestPrintLabeled(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name  string
		print func(w io.Writer, msg string) (err error)
		msg   string
		want  string
	}{
		{name: "info message", print: cmd.PrintInfo, msg: "something happened", want: "Info: something happened\n"},
		{name: "info empty", print: cmd.PrintInfo, msg: "", want: "Info: \n"},
		{name: "info multibyte", print: cmd.PrintInfo, msg: "更新があります", want: "Info: 更新があります\n"},
		{name: "error message", print: cmd.PrintError, msg: "something happened", want: "Error: something happened\n"},
		{name: "error empty", print: cmd.PrintError, msg: "", want: "Error: \n"},
		{name: "warn message", print: cmd.PrintWarn, msg: "something happened", want: "Warning: something happened\n"},
		{name: "warn empty", print: cmd.PrintWarn, msg: "", want: "Warning: \n"},
		{name: "warn multibyte", print: cmd.PrintWarn, msg: "更新の確認に失敗しました", want: "Warning: 更新の確認に失敗しました\n"},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// A buffer is not a terminal, so the output must not contain escape sequences.
			var buf bytes.Buffer
			err := tc.print(&buf, tc.msg)
			assert.NoError(t, err)
			assert.Equal(t, tc.want, buf.String())
		})
	}
}
