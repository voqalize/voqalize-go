// Package leaky refers to unlisted types from its exported API. gosurface
// must refuse to list it; each "leak" comment names an expected error.
package leaky

import "example.com/leaky/internal/wire"

type hidden struct{ X int }

type number interface{ ~int | ~float64 }

type inner struct {
	Promo hidden // leak: promoted to Outer as Outer.Promo
	quiet hidden // unexported: fine
}

// Outer embeds an unexported type: fine in itself.
type Outer struct {
	Field hidden    // leak
	Ptrs  []*hidden // leak
	Thing wire.Thing
	inner
	secret hidden // unexported: fine
}

func (Outer) Method() *hidden { return nil } // leak

func Make() hidden                          { return hidden{} }          // leak
func Take(m map[string]hidden)              {}                           // leak
func Gen[T number](t T) T                   { return t }                 // leak (constraint)
func Literal() struct{ inner }              { return struct{ inner }{} } // leak (promoted Promo)
func Fine(o *Outer, a Alias) (Alias, error) { return a, nil }

var V hidden // leak

type Fn func(hidden) error // leak

type Alias = hidden // fine: an exported alias carries the members

type SliceAlias = []hidden // leak

type Iface interface {
	M() chan hidden // leak
}

type Box[T number] struct{ V T } // leak (constraint)
