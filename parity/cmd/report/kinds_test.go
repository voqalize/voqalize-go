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
		if got := kindCompatible(tc.py, tc.go_); got != tc.ok {
			t.Errorf("kindCompatible(%s, %s %q) = %v, want %v", tc.py, tc.go_.Kind, tc.go_.Signature, got, tc.ok)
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
