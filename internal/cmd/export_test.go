package cmd

// Export unexported identifiers for the tests in the cmd_test package.
var (
	PrintInfo  = printInfo
	PrintWarn  = printWarn
	PrintError = printError
)
