// Package fixture exercises every kind of item gosurface lists.
package fixture

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"example.com/fixture/internal/wire"
)

// Constants: untyped, typed, every literal kind.
const (
	Answer = 42
	Name   = "brain"
	Ratio  = 0.25
	Third  = 1.0 / 3
	On     = true
	hidden = 1
)

// Color is an enum-like defined type.
type Color int

const (
	Red Color = iota
	Green
)

// Variables, including error sentinels.
var (
	Default   = Config{Name: "x"}
	ErrClosed = errors.New("closed")
	ErrCoded  = &WireError{Code: 1}
	Limit     int
	unexp     int
)

// Functions, including a generic one.
func New(name string) *Client                 { return &Client{} }
func Map[T, U any](xs []T, f func(T) U) []U   { return nil }
func Stream(ctx context.Context) <-chan *Item { return nil }
func helper()                                 {}

// Item is a plain struct.
type Item struct{ ID string }

// Base is a listed struct that others embed.
type Base struct{ ID string }

func (Base) Describe() string { return "" }

// inner is unexported: what it promotes is listed where it is embedded.
type inner struct {
	Promoted int
	deep
}

func (*inner) Hello() string { return "" }

type deep struct{ Deeper bool }

func (deep) Dive() {}

// Config embeds a listed type, an unlisted one and an external one.
type Config struct {
	Name    string
	Timeout *int
	secret  int
	Base
	inner
	sync.Mutex
}

// Client has value and pointer methods.
type Client struct{}

func (c *Client) Close() error { return nil }
func (c Client) Name() string  { return "" }
func (c *Client) private()     {}

// Brain is an interface embedding a listed, an unlisted and an external one.
type Brain interface {
	OnUserMessage(ctx context.Context, text string) error
	Greeter
	idler
	fmt.Stringer
}

// Greeter is a listed interface.
type Greeter interface{ Greet() string }

type idler interface{ OnIdle(level int) }

// Number is a constraint interface.
type Number interface{ ~int | ~float64 }

// WireError is an error type with a pointer receiver.
type WireError struct{ Code int }

func (e *WireError) Error() string { return "" }

// Code is a non-struct error type with a value receiver.
type Code string

func (c Code) Error() string { return string(c) }

// Handler is a function type.
type Handler func(string) error

// Pair is a generic struct.
type Pair[K comparable, V any] struct {
	Key K
	Val V
}

func (p Pair[K, V]) Swap() Pair[K, V] { return p }

// Same is an alias of a listed type: no members of its own.
type Same = Base

// Envelope exposes an internal type, so it carries that type's members.
type Envelope = wire.Envelope
