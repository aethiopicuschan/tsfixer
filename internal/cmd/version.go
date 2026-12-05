package cmd

import "runtime/debug"

var version string

func init() {
	bi, ok := debug.ReadBuildInfo()
	if ok && bi.Main.Version != "" {
		version = bi.Main.Version
	} else {
		version = "unknown"
	}
}

func GetVersion() string {
	return version
}
