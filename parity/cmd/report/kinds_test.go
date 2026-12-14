package main

import (
	"strings"
	"testing"
)

func TestKindCompatible(t *testing.T) {
	g := func(kind, sig string) SurfaceItem { return SurfaceItem{ID: "voqalize.X", Kind: kind, Signature: sig} }
	cases := []struct {
		py  string
		go_ SurfaceItem
		ok  bool
	}{
		{"module", g("module", ""), true},
		{"module", g("struct", "struct"), false},
		{"class", g("struct", "struct"), true},
		{"class", g("interface", "interface"), true},
		{"class", g("type", "string"), true},
		{"class", g("exception", "struct"), true},
		{"class", g("enum", ""), true},
		{"class", g("attribute", "*Config"), true},
		{"class", g("attribute", "func(name string) *Client"), false}, // a constructor variable
		{"class", g("function", "func() *Client"), false},             // a constructor: go_only
		{"class", g("method", "(Client) func()"), false},
		{"class", g("module", ""), false},
		{"enum", g("type", "string"), true},
		{"exception", g("exception", "struct"), true},
		{"exception", g("field", "error"), false},
		{"type", g("type", "= Base"), true},
		{"interface", g("interface", "interface"), true},
		{"method", g("method", "(*Client) func() error"), true},
		{"method", g("function", "func() error"), true},
		{"method", g("field", "func(string) error"), true},
		{"method", g("field", "embedded func()"), true},
		{"method", g("field", "string"), false},
		{"method", g("interface", "interface"), true},
		{"method", g("interface", "[T any] interface"), true},
		{"method", g("interface", "interface{~int | ~float64}"), false}, // a constraint
		{"method", g("struct", "struct"), false},
		{"method", g("constant", "untyped int"), false},
		{"function", g("function", "func[T any](x T) T"), true},
		{"function", g("attribute", "func()"), false},
		{"field", g("field", "string"), true},
		{"field", g("method", "(Config) func() string"), true},
		{"field", g("attribute", "int"), true},
		{"field", g("constant", "untyped int"), true},
		{"field", g("function", "func() int"), false},
		{"attribute", g("constant", "Color"), true},
		{"attribute", g("struct", "struct"), false},
		{"constant", g("constant", "untyped string"), true},
		{"constant", g("attribute", "time.Duration"), true},
		{"constant", g("field", "int"), false},
		{"constant", g("function", "func() int"), false},
		{"enum_value", g("constant", "Move"), true},
		{"enum_value", g("type", "string"), false},
		{"cli_command", g("cli_command", ""), true},
		{"cli_command", g("cli_flag", ""), false},
		{"cli_flag", g("cli_flag", ""), true},
		{"cli_flag", g("function", "func()"), false},
	}
	for _, tc := range cases {
		if got := kindCompatible(tc.py, tc.go_, nil); got != tc.ok {
			t.Errorf("kindCompatible(%s, %s %q) = %v, want %v", tc.py, tc.go_.Kind, tc.go_.Signature, got, tc.ok)
		}
	}
}

// A named func type of the module (type Fn func(), generic or not, and
// aliases of it) is func-typed in both directions: a method may map to a
// field of that type, and a class may not map to a variable of it.
func TestKindCompatibleNamedFunc(t *testing.T) {
	str := func(s string) *string { return &s }
	items := []SurfaceItem{
		{ID: "voqalize", Kind: "module"},
		{ID: "voqalize.Fn", Kind: "type", Parent: str("voqalize"), Signature: "func(ctx context.Context) error"},
		{ID: "voqalize.Gen", Kind: "type", Parent: str("voqalize"), Signature: "[T any] func(T) error"},
		{ID: "voqalize.Alias", Kind: "type", Parent: str("voqalize"), Signature: "= Fn"},
		{ID: "voqalize.AliasAlias", Kind: "type", Parent: str("voqalize"), Signature: "= Alias"},
		{ID: "voqalize.Lit", Kind: "type", Parent: str("voqalize"), Signature: "= func()"},
		{ID: "voqalize.Name", Kind: "type", Parent: str("voqalize"), Signature: "string"},
		{ID: "voqalize.AliasName", Kind: "type", Parent: str("voqalize"), Signature: "= Name"},
		{ID: "voqalize.S", Kind: "struct", Parent: str("voqalize"), Signature: "struct"},
		{ID: "voqalize/wire", Kind: "module"},
		{ID: "voqalize/wire.Fn", Kind: "type", Parent: str("voqalize/wire"), Signature: "func()"},
		{ID: "voqalize/wire.T", Kind: "struct", Parent: str("voqalize/wire"), Signature: "struct"},
	}
	goItems := map[string]SurfaceItem{}
	for _, it := range items {
		goItems[it.ID] = it
	}
	in := func(parent, kind, sig string) SurfaceItem {
		return SurfaceItem{ID: parent + ".X", Kind: kind, Parent: str(parent), Signature: sig}
	}
	cases := []struct {
		name string
		py   string
		go_  SurfaceItem
		ok   bool
	}{
		{"method to field of a named func type", "method", in("voqalize.S", "field", "Fn"), true},
		{"method to field of a generic named func type", "method", in("voqalize.S", "field", "Gen[int]"), true},
		{"method to field of an alias of it", "method", in("voqalize.S", "field", "Alias"), true},
		{"method to field of an alias of an alias", "method", in("voqalize.S", "field", "AliasAlias"), true},
		{"method to field of an alias of a func literal", "method", in("voqalize.S", "field", "Lit"), true},
		{"method to embedded named func", "method", in("voqalize.S", "field", "embedded Fn"), true},
		{"method to field naming it from another package", "method", in("voqalize/wire.T", "field", "voqalize.Fn"), true},
		{"unqualified name resolves in its own package", "method", in("voqalize/wire.T", "field", "Fn"), true},
		{"method to field of a named non-func type", "method", in("voqalize.S", "field", "Name"), false},
		{"method to field of an alias of a non-func", "method", in("voqalize.S", "field", "AliasName"), false},
		{"method to field of a pointer to a named func", "method", in("voqalize.S", "field", "*Fn"), false},
		{"method to field of a slice of a named func", "method", in("voqalize.S", "field", "[]Fn"), false},
		{"method to field of another module's func type", "method", in("voqalize.S", "field", "net/http.HandlerFunc"), false},
		{"class to variable of a named func type", "class", in("voqalize", "attribute", "Fn"), false},
		{"class to variable of an alias of it", "class", in("voqalize", "attribute", "Alias"), false},
		{"class to variable of a named non-func type", "class", in("voqalize", "attribute", "Name"), true},
		{"function to variable of a named func type", "function", in("voqalize", "attribute", "Fn"), false},
	}
	for _, tc := range cases {
		if got := kindCompatible(tc.py, tc.go_, goItems); got != tc.ok {
			t.Errorf("%s: kindCompatible(%s, %s %q) = %v, want %v", tc.name, tc.py, tc.go_.Kind, tc.go_.Signature, got, tc.ok)
		}
	}
}

// A same/differs entry whose kinds do not match is an error unless it has
// kind_ok; kind_ok where kinds match is an error too.
func TestKindMismatchInReport(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(in *Inputs)
		want   string // substring of the single kind mismatch; "" = none
	}{
		{"class to method", func(in *Inputs) {
			in.Map.Items["voqalize.sdk.Brain"] = Entry{Status: StatusSame, Go: "voqalize.Speaker.Start"}
			in.Map.GoOnly = map[string]GoOnly{}
			in.Map.Items["voqalize.sdk.Brain.on_greeting"] = Entry{Status: StatusDiffers, Go: "voqalize.Speaker", Reason: "a class stands for it"}
		}, ""}, // checked below: two mismatches
		{"method to module", func(in *Inputs) {
			in.Map.Items["voqalize.sdk.Brain.on_user_message"] = Entry{Status: StatusDiffers, Go: "voqalize", Reason: "it is the package"}
			in.Map.Items["voqalize.sdk.Brain.on_greeting"] = Entry{Status: StatusDiffers, Go: "voqalize.Brain.OnUserMessage", Reason: "folded into OnUserMessage"}
		}, "voqalize.sdk.Brain.on_user_message: python kind method cannot map to go kind module (voqalize)"},
		{"mismatch with kind_ok passes", func(in *Inputs) {
			in.Map.Items["voqalize.sdk.Brain.on_user_message"] = Entry{Status: StatusDiffers, Go: "voqalize", Reason: "it is the package", KindOK: "the package plays the method"}
			in.Map.Items["voqalize.sdk.Brain.on_greeting"] = Entry{Status: StatusDiffers, Go: "voqalize.Brain.OnUserMessage", Reason: "folded into OnUserMessage"}
		}, ""},
		{"kind_ok where kinds match", func(in *Inputs) {
			e := in.Map.Items["voqalize.sdk.Brain"]
			e.KindOK = "not needed at all"
			in.Map.Items["voqalize.sdk.Brain"] = e
		}, "voqalize.sdk.Brain: kind_ok is set but python kind class maps to go kind interface"},
		{"pending entries are not kind-checked", func(in *Inputs) {
			in.Map.Items["voqalize.sdk.wire.ErrorCode.INTERNAL"] = Entry{Status: StatusPending, Phase: ptr(1), Go: "voqalize.NewThing"}
		}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := loadClean(t)
			tc.mutate(in)
			r := analyze(in)
			var got []string
			for _, p := range r.Problems {
				if p.Class == ClassKindMismatch {
					got = append(got, p.ID+": "+p.Msg)
				}
			}
			if tc.name == "class to method" {
				if len(got) != 2 || !strings.Contains(got[0], "python kind class cannot map to go kind method") ||
					!strings.Contains(got[1], "python kind method cannot map to go kind struct") {
					t.Fatalf("got %q", got)
				}
				return
			}
			if tc.want == "" {
				if len(got) != 0 {
					t.Fatalf("got %q", got)
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0], tc.want) {
				t.Fatalf("got %q, want one containing %q\n%s", got, tc.want, problemsText(r))
			}
		})
	}
}
