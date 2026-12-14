//go:build ignore

package hidden

func helper() {}

type quiet struct{}

// Exported is a method of an unexported type: not API.
func (quiet) Exported() {}
