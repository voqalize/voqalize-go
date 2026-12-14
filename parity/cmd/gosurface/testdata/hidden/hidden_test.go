//go:build mytag

package hidden

// ExportedHelper is in a test file: not API.
func ExportedHelper() {}
