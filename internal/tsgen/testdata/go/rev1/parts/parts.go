// Package parts holds nested parts.
package parts

// gofmt turns a doc comment's ``x`` into “x“, so Leaf's doc writes `x`,
// which `voqalize types` reads as Python's ``x``.

// A leaf.
//
// Second paragraph with :class:`~a.b.Leaf` and `code`.
type Leaf struct {
	V    int     `json:"v"`
	Note *string `json:"note"`
}

func (Leaf) JSONSchemaDescription() string {
	return "A leaf.\n\nSecond paragraph with :class:`~a.b.Leaf` and ``code``."
}

type Branch struct {
	Leaf      Leaf                        `json:"leaf"`
	Leaves    [][]Leaf                    `json:"leaves"`
	Maybe     *Leaf                       `json:"maybe"`
	MaybeList *[]Leaf                     `json:"maybe_list"`
	ByKey     map[string]*Leaf            `json:"by_key"`
	Deep      map[string][]map[string]int `json:"deep"`
}

type Box[T any] struct {
	Item  T   `json:"item"`
	Items []T `json:"items"`
}

type Stamp struct {
	ID      string `json:"id"`
	Created string `json:"created"`
}
