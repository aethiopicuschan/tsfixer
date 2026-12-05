package main

import (
	"os"

	"github.com/aethiopicuschan/tsfixer/internal/cmd"
)

func main() {
	// The error is already reported by Execute.
	if err := cmd.Execute(); err != nil {
		os.Exit(1)
	}
}
