//go:build cgo

package hidden

// CgoTagged needs the cgo build tag, without importing C.
var CgoTagged = 1
