package main

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"testing"
)

var update = flag.Bool("update", false, "rewrite testdata/fixture.json")

func listFixture(t *testing.T) (*Surface, []byte) {
	t.Helper()
	s, err := List(filepath.Join("testdata", "fixture"), "fixture", "dev")
	if err != nil {
		t.Fatal(err)
	}
	data, err := s.JSON()
	if err != nil {
		t.Fatal(err)
	}
	return s, data
}

// The whole fixture surface matches the reviewed golden file.
func TestFixtureGolden(t *testing.T) {
	_, got := listFixture(t)
	golden := filepath.Join("testdata", "fixture.json")
	if *update {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("surface differs from %s (run go test -run TestFixtureGolden -update and review the diff):\n%s", golden, got)
	}
}

// Two runs give byte-identical output.
func TestDeterministic(t *testing.T) {
	_, a := listFixture(t)
	_, b := listFixture(t)
	if !bytes.Equal(a, b) {
		t.Fatal("two runs differ")
	}
}

// Each rule, checked by name so a failure says which one broke.
func TestRules(t *testing.T) {
	s, _ := listFixture(t)
	byID := map[string]Item{}
	for i, it := range s.Items {
		if i > 0 && s.Items[i-1].ID >= it.ID {
			t.Errorf("items not sorted/unique at %s", it.ID)
		}
		byID[it.ID] = it
	}
	if s.Language != "go" || s.Source != "example.com/fixture@dev" {
		t.Errorf("header = %q %q", s.Language, s.Source)
	}

	want := []struct{ id, kind, parent, sig, value string }{
		{"fixture", "module", "", "", ""},
		{"fixture/stage", "module", "", "", ""},
		{"fixture.Answer", "constant", "fixture", "untyped int", "42"},
		{"fixture.Name", "constant", "fixture", "untyped string", `"brain"`},
		{"fixture.Ratio", "constant", "fixture", "untyped float", "0.25"},
		{"fixture.Third", "constant", "fixture", "untyped float", "0.3333333333333333"},
		{"fixture.On", "constant", "fixture", "untyped bool", "true"},
		{"fixture.Green", "constant", "fixture", "Color", "1"},
		{"fixture/stage.MoveLeft", "constant", "fixture/stage", "Move", `"left"`},
		{"fixture.Limit", "attribute", "fixture", "int", ""},
		{"fixture.Default", "attribute", "fixture", "Config", ""},
		{"fixture.ErrClosed", "exception", "fixture", "error", ""},
		{"fixture.ErrCoded", "exception", "fixture", "*WireError", ""},
		{"fixture.New", "function", "fixture", "func(name string) *Client", ""},
		{"fixture.Map", "function", "fixture", "func[T, U any](xs []T, f func(T) U) []U", ""},
		{"fixture.Stream", "function", "fixture", "func(ctx context.Context) <-chan *Item", ""},
		{"fixture/stage.Apply", "function", "fixture/stage", "func(m Move, c *fixture.Config) error", ""},
		{"fixture.Config", "struct", "fixture", "struct", ""},
		{"fixture.Config.Name", "field", "fixture.Config", "string", ""},
		{"fixture.Config.Base", "field", "fixture.Config", "embedded Base", ""},
		{"fixture.Config.Mutex", "field", "fixture.Config", "embedded sync.Mutex", ""},
		{"fixture.Config.Promoted", "field", "fixture.Config", "int", ""},
		{"fixture.Config.Deeper", "field", "fixture.Config", "bool", ""},
		{"fixture.Config.Hello", "method", "fixture.Config", "(*Config) func() string", ""},
		{"fixture.Config.Dive", "method", "fixture.Config", "(Config) func()", ""},
		{"fixture.Base.Describe", "method", "fixture.Base", "(Base) func() string", ""},
		{"fixture.Client.Close", "method", "fixture.Client", "(*Client) func() error", ""},
		{"fixture.Client.Name", "method", "fixture.Client", "(Client) func() string", ""},
		{"fixture.Brain", "interface", "fixture", "interface", ""},
		{"fixture.Brain.OnUserMessage", "method", "fixture.Brain", "func(ctx context.Context, text string) error", ""},
		{"fixture.Brain.Greeter", "field", "fixture.Brain", "embedded Greeter", ""},
		{"fixture.Brain.OnIdle", "method", "fixture.Brain", "func(level int)", ""},
		{"fixture.Brain.Stringer", "field", "fixture.Brain", "embedded fmt.Stringer", ""},
		{"fixture.Number", "interface", "fixture", "interface{~int | ~float64}", ""},
		{"fixture.WireError", "exception", "fixture", "struct", ""},
		{"fixture.Code", "exception", "fixture", "string", ""},
		{"fixture.Handler", "type", "fixture", "func(string) error", ""},
		{"fixture.Color", "type", "fixture", "int", ""},
		{"fixture.Pair", "struct", "fixture", "[K comparable, V any] struct", ""},
		{"fixture.Pair.Key", "field", "fixture.Pair", "K", ""},
		{"fixture.Pair.Swap", "method", "fixture.Pair", "(Pair) func() Pair[K, V]", ""},
		{"fixture.Same", "type", "fixture", "= Base", ""},
		{"fixture.Envelope", "type", "fixture", "= fixture/internal/wire.Envelope", ""},
		{"fixture.Envelope.Body", "field", "fixture.Envelope", "[]byte", ""},
		{"fixture.Envelope.Size", "method", "fixture.Envelope", "(*Envelope) func() int", ""},
	}
	for _, w := range want {
		it, ok := byID[w.id]
		if !ok {
			t.Errorf("missing %s", w.id)
			continue
		}
		parent := ""
		if it.Parent != nil {
			parent = *it.Parent
		}
		if it.Kind != w.kind || parent != w.parent || it.Signature != w.sig || it.Value != w.value {
			t.Errorf("%s = {%s %q %q %q}, want {%s %q %q %q}", w.id,
				it.Kind, parent, it.Signature, it.Value, w.kind, w.parent, w.sig, w.value)
		}
	}

	for _, id := range []string{
		"fixture.hidden", "fixture.unexp", "fixture.helper", "fixture.inner", "fixture.idler",
		"fixture.Client.private", "fixture.Config.secret",
		"fixture.Config.ID",       // promoted from a listed type: listed at Base only
		"fixture.Config.Describe", // same
		"fixture.Config.Lock",     // promoted from an external type: the field stands for it
		"fixture.Same.ID",         // alias of a listed type
		"fixture.Brain.Greet",     // promoted from a listed interface
		"fixture.Brain.String",    // promoted from an external interface

		// An internal package and a command.
		"fixture/internal/wire", "fixture/internal/wire.Envelope",
		"fixture/cmd/tool", "fixture/cmd/tool.Exported",
	} {
		if _, ok := byID[id]; ok {
			t.Errorf("listed %s, which must not be", id)
		}
	}
}
