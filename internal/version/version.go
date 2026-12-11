// Package version holds the gemini-hands binary version string.
// Release builds override Version with -X.
package version

// Version is the binary version. CI sets it from the git ref.
var Version = "0.1.13"
