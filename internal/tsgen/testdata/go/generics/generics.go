// Package generics instantiates generic structs with built-in type
// arguments; pydantic names each def by the Python types (Box[list[int]] is
// Box_list_int__).
package generics

import "time"

type Leaf struct {
	V int `json:"v"`
}

type Box[T any] struct {
	Item T `json:"item"`
}

type Pair[T, U any] struct {
	A T `json:"a"`
	B U `json:"b"`
}

//voqalize:action
type All struct {
	A Box[[]int]                `json:"a"`
	B Box[float64]              `json:"b"`
	C Box[bool]                 `json:"c"`
	D Pair[int, string]         `json:"d"`
	E Box[map[string]*Leaf]     `json:"e"`
	F Box[Pair[int, string]]    `json:"f"`
	H Box[any]                  `json:"h"`
	I Box[time.Time]            `json:"i"`
	J Box[[]byte]               `json:"j"`
	K Box[*[]map[int8]struct{}] `json:"k"`
}
