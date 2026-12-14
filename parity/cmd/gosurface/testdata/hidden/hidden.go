// Package hidden has API in files no listed platform compiles.
package hidden

// Visible builds everywhere.
func Visible() {}

// Shown builds everywhere.
type Shown struct{}
