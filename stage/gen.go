package stage

import (
	"fmt"
	"go/format"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/wire"
)

// `voqalize stage gen`: a Stage Spec, written out for the brain, the page and
// the prompt (Python's stage.gen).
//
// Files come out of one spec, so the move ids, classes and arguments are
// typed on both sides and written by nobody:
//
//   - Go ([RenderGo]): a struct per move with arguments, a [Move] variable
//     per move, the [MoveSet], the prompt's lines and the spec's hash. A
//     brain imports them instead of declaring its moves. (Python's
//     render_python writes the same as a Python module.)
//   - TypeScript ([RenderTypeScript]): the spec's moves, handed to
//     defineScene from @voqalize/stage, which infers every move's argument
//     type from them. What only the brain reads (claims, objects, the
//     prompt's lines) stays out of it. Byte for byte Python's.
//   - JSON ([RenderJSON]): the page's spec, for a page with no build step.
//     Byte for byte Python's.
//   - Prompt lines ([RenderPrompt]): the line each cue is taught with. Byte
//     for byte Python's.
//
// A regenerated file diffs clean against the checked-in one; diffing them is
// how a stale copy is caught.

// PageSpec returns the spec as the page reads it: its kits merged in, and
// what only the brain reads (claims, objects, prompt lines, notes, docs,
// languages, a slice's window, an event's note, react and ask) left out. It
// is the JSON Python's page_spec dict dumps to (json.dumps default
// settings), keys in Python's order.
func PageSpec(spec *StageSpec) wire.JSON {
	b, err := pyjson.Dump(pageTree(spec.tree()))
	if err != nil {
		panic("voqalize: stage: " + err.Error()) // a spec's tree always dumps
	}
	return wire.JSON(b)
}

// RenderJSON returns the page's half for a page with no build step:
// PageSpec as json.dumps(indent=2, ensure_ascii=False) writes it, then a
// newline, byte for byte Python's render_json.
func RenderJSON(spec *StageSpec) string {
	return dumpPage(spec) + "\n"
}

// RenderTypeScript returns the page's half: PageSpec, handed to
// defineScene, byte for byte Python's render_typescript. source names the
// spec file and command the command that regenerates the output, for the
// file's header.
func RenderTypeScript(spec *StageSpec, source, command string) string {
	return strings.Join([]string{
		"// Generated from " + source + " by `voqalize stage gen`. Do not edit — regenerate with:",
		"//   " + command,
		`import { defineScene } from "@voqalize/stage";`,
		"",
		"/** The moves of " + spec.ID + ", from its Stage Spec. */",
		"export const scene = defineScene(" + dumpPage(spec) + ");",
		"",
		`export const SPEC_SHA256 = "` + spec.SHA256() + `";`,
		"",
	}, "\n")
}

// RenderPrompt returns the line each cue is taught with, one per line (each
// ending in a newline; "" for none), byte for byte Python's render_prompt.
func RenderPrompt(spec *StageSpec) string {
	lines := spec.PromptLines()
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

// RenderGo returns the brain's half as a Go file of package pkg ("" for the
// spec's id): an argument struct per move, a Move variable per move, the
// MoveSet, the prompt's lines, the spec itself and its hash, formatted as
// gofmt formats it. source names the spec file and command the command that
// regenerates it, for the file's "Code generated ... DO NOT EDIT." header.
// It fails only when the file is not Go gofmt can read: pkg not an
// identifier (a spec's id always is one).
func RenderGo(spec *StageSpec, pkg, source, command string) (string, error) {
	g := newGoGen(spec, pkg, source, command)
	g.file()
	out, err := format.Source([]byte(g.b.String()))
	if err != nil {
		return "", fmt.Errorf("voqalize: stage: the Go file for %s is not Go: %w", spec.ID, err)
	}
	return string(out), nil
}

// ─── The page's half ─────────────────────────────────────────────────────────

// dumpPage is the page's spec as json.dumps(indent=2, ensure_ascii=False)
// writes it.
func dumpPage(spec *StageSpec) string {
	b, err := pyjson.DumpWith(pageTree(spec.tree()), pyjson.DumpOptions{Indent: 2, NoASCII: true})
	if err != nil {
		panic("voqalize: stage: " + err.Error()) // a spec's tree always dumps
	}
	return string(b)
}

// brainOnly are a move's keys only the brain reads (Python's _BRAIN_ONLY).
var brainOnly = []string{"say", "claims", "objects", "doc", "notes"}

// pageTree is Python's page_spec on the spec's model_dump tree: the keys only
// the brain reads removed, in place, as Python pops them.
func pageTree(data pyjson.Object) pyjson.Object {
	data = without(data, "$schema", "languages")
	data = eachObject(data, "moves", func(move pyjson.Object) pyjson.Object {
		move = without(move, brainOnly...)
		return eachObject(move, "args", func(arg pyjson.Object) pyjson.Object { return without(arg, "doc") })
	})
	data = eachObject(data, "slices", func(sl pyjson.Object) pyjson.Object {
		sl = without(sl, "doc", "window")
		return eachObject(sl, "fields", dropDocs)
	})
	data = eachObject(data, "events", func(e pyjson.Object) pyjson.Object {
		return without(e, "note", "doc", "react", "ask")
	})
	data = without(data, "kits") // already merged into the moves, slices and events
	return eachObject(data, "plugins", func(p pyjson.Object) pyjson.Object {
		p = without(p, "doc")
		p = eachObject(p, "args", func(arg pyjson.Object) pyjson.Object { return without(arg, "doc") })
		return eachObject(p, "output", dropDocs)
	})
}

// dropDocs is Python's _drop_docs for one field: its doc removed, and its
// fields' docs.
func dropDocs(f pyjson.Object) pyjson.Object {
	return eachObject(without(f, "doc"), "fields", dropDocs)
}

// without is o with the keys removed.
func without(o pyjson.Object, keys ...string) pyjson.Object {
	out := o[:0:0]
	for _, m := range o {
		drop := false
		for _, k := range keys {
			if m.Key == k {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, m)
		}
	}
	return out
}

// eachObject is o with each object of its list key changed by f.
func eachObject(o pyjson.Object, key string, f func(pyjson.Object) pyjson.Object) pyjson.Object {
	out := make(pyjson.Object, len(o))
	copy(out, o)
	for i, m := range out {
		list, ok := m.Value.([]any)
		if m.Key != key || !ok {
			continue
		}
		items := make([]any, len(list))
		for j, item := range list {
			if obj, ok := item.(pyjson.Object); ok {
				items[j] = f(obj)
			} else {
				items[j] = item
			}
		}
		out[i].Value = items
	}
	return out
}

// ─── The brain's half, in Go ─────────────────────────────────────────────────

// goGen writes RenderGo's file. Names in it:
//
//   - a move's name is the last part of its id, or its whole id (dots as
//     underscores) when two moves share a last part (Python's _names);
//     CamelCase of its words (split at . and _) names its Move variable and
//     its <Name>Args struct;
//   - an argument's field is CamelCase of its name; an enum is a string type
//     <Name><Field> with a constant per value, <Type><Value> (the value's
//     letters and digits in CamelCase; Empty for none);
//   - a slice's constant is Slice<Id>, of type SliceID;
//   - a name taken already gets 2, 3, … appended.
type goGen struct {
	spec    *StageSpec
	pkg     string
	source  string
	command string
	b       strings.Builder
	taken   map[string]bool
}

// goKeywords are the words a package cannot be named (main is a command).
var goKeywords = map[string]bool{
	"break": true, "case": true, "chan": true, "const": true, "continue": true, "default": true,
	"defer": true, "else": true, "fallthrough": true, "for": true, "func": true, "go": true,
	"goto": true, "if": true, "import": true, "interface": true, "map": true, "package": true,
	"range": true, "return": true, "select": true, "struct": true, "switch": true, "type": true,
	"var": true, "main": true,
}

func newGoGen(spec *StageSpec, pkg, source, command string) *goGen {
	if pkg == "" {
		pkg = spec.ID
		if goKeywords[pkg] {
			pkg += "_"
		}
	}
	g := &goGen{spec: spec, pkg: pkg, source: source, command: command, taken: map[string]bool{}}
	for _, n := range []string{"Spec", "SpecSHA256", "Moves", "PromptLines", "SliceID", "ReadRequest"} {
		g.taken[n] = true
	}
	return g
}

// name returns want, or want with a number appended when it is taken, and
// takes it.
func (g *goGen) name(want string) string {
	got := want
	for i := 2; g.taken[got]; i++ {
		got = want + strconv.Itoa(i)
	}
	g.taken[got] = true
	return got
}

func (g *goGen) p(format string, args ...any) {
	fmt.Fprintf(&g.b, format, args...)
	g.b.WriteByte('\n')
}

// comment writes text as // lines at indent, a line per line of text,
// with what Go refuses even in a comment written as an escape
// (commentSafe).
func (g *goGen) comment(indent, text string) {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		line = commentSafe(strings.TrimRightFunc(line, unicode.IsSpace))
		if line == "" {
			g.p("%s//", indent)
		} else {
			g.p("%s// %s", indent, line)
		}
	}
}

// commentSafe is text a Go comment can hold: the compiler refuses a NUL, a
// byte order mark after the file's start and bytes that are not UTF-8
// anywhere in a file, comments included, so each is written as an escape:
// \x00, \ufeff, a lone surrogate (kept as WTF-8, as Python keeps it) as
// \udXXX, any other such byte as \xNN.
func commentSafe(s string) string {
	if utf8.ValidString(s) && !strings.ContainsAny(s, "\x00\ufeff") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == 0:
			b.WriteString(`\x00`)
		case r == '\ufeff':
			b.WriteString(`\ufeff`)
		case r == utf8.RuneError && n == 1:
			if s[i] == 0xED && i+2 < len(s) && s[i+1]&0xE0 == 0xA0 && s[i+2]&0xC0 == 0x80 {
				sur := rune(s[i]&0x0F)<<12 | rune(s[i+1]&0x3F)<<6 | rune(s[i+2]&0x3F)
				fmt.Fprintf(&b, `\u%04x`, sur)
				n = 3
			} else {
				fmt.Fprintf(&b, `\x%02x`, s[i])
			}
		default:
			b.WriteString(s[i : i+n])
		}
		i += n
	}
	return b.String()
}

// moveNames is Python's _names: each move's name in generated code.
func moveNames(spec *StageSpec) []string {
	last := make([]string, len(spec.Moves))
	count := map[string]int{}
	for i, m := range spec.Moves {
		last[i] = m.ID[strings.LastIndex(m.ID, ".")+1:]
		count[last[i]]++
	}
	out := make([]string, len(spec.Moves))
	for i, m := range spec.Moves {
		if count[last[i]] == 1 {
			out[i] = last[i]
		} else {
			out[i] = strings.ReplaceAll(m.ID, ".", "_")
		}
	}
	return out
}

// camel is Python's _camel: the words of name (split at . and _), each with
// its first letter upper-cased.
func camel(name string) string {
	var b strings.Builder
	for _, w := range strings.FieldsFunc(name, func(r rune) bool { return r == '.' || r == '_' }) {
		r, size := utf8.DecodeRuneInString(w)
		b.WriteRune(unicode.ToUpper(r))
		b.WriteString(w[size:])
	}
	return b.String()
}

// valueName is an enum value as the tail of a Go identifier: its runs of
// letters and digits, each with its first letter upper-cased; "Empty" when
// it has none.
func valueName(v string) string {
	var b strings.Builder
	for _, w := range strings.FieldsFunc(v, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		r, size := utf8.DecodeRuneInString(w)
		b.WriteRune(unicode.ToUpper(r))
		b.WriteString(w[size:])
	}
	if b.Len() == 0 {
		return "Empty"
	}
	return b.String()
}

// goString is s as a Go string literal: raw when it can be.
func goString(s string) string {
	if utf8.ValidString(s) && !strings.ContainsAny(s, "`\r\ufeff\x00") {
		return "`" + s + "`"
	}
	return strconv.Quote(s)
}

func goStrings(values []string) string {
	q := make([]string, len(values))
	for i, v := range values {
		q[i] = strconv.Quote(v)
	}
	return "[]string{" + strings.Join(q, ", ") + "}"
}

var goScalars = map[string]string{"": "string", "string": "string", "integer": "int64", "number": "float64", "boolean": "bool"}

var classConsts = map[MoveClass]string{
	MoveClassLook:       "stage.MoveClassLook",
	MoveClassNavigate:   "stage.MoveClassNavigate",
	MoveClassReversible: "stage.MoveClassReversible",
	MoveClassConfirmed:  "stage.MoveClassConfirmed",
}

func (g *goGen) file() {
	spec := g.spec
	g.p(`// Code generated from %s by "voqalize stage gen". DO NOT EDIT.`, oneLine(g.source))
	g.p("// Regenerate with:")
	g.p("//")
	g.p("//\t%s", oneLine(g.command))
	g.p("")
	g.p("// Package %s holds the moves of %s, from its Stage Spec.", g.pkg, spec.ID)
	g.p("package %s", g.pkg)
	g.p("")
	g.p(`import "github.com/voqalize/voqalize-go/stage"`)
	g.p("")
	g.p("// specJSON is the spec itself, as StageSpec.Canonical writes it, carried here")
	g.p("// so the brain never reads the JSON at run time (and a deploy that ships")
	g.p("// this file ships the spec with it).")
	g.p("const specJSON = %s", goString(spec.Canonical()))
	g.p("")
	g.p("// Spec is the spec, loaded from the text carried here.")
	g.p("var Spec = func() *stage.StageSpec {")
	g.p("\ts, err := stage.LoadSpec([]byte(specJSON))")
	g.p("\tif err != nil {")
	g.p("\t\tpanic(err)")
	g.p("\t}")
	g.p("\treturn s")
	g.p("}()")
	g.p("")
	g.p("// SpecSHA256 is the spec's hash: a page reading another spec reports a different")
	g.p("// one.")
	g.p("const SpecSHA256 = %q", spec.SHA256())

	names := moveNames(spec)
	vars := make([]string, len(spec.Moves))
	for i, move := range spec.Moves {
		base := camel(names[i])
		vars[i] = g.name(base)
		g.args(move, g.name(base+"Args"), base)
	}
	for i, move := range spec.Moves {
		g.p("")
		g.comment("", fmt.Sprintf("%s is the move %s.", vars[i], move.ID))
		if strings.TrimSpace(move.Doc) != "" {
			g.p("//")
			g.comment("", move.Doc)
		}
		for _, note := range move.Notes {
			g.p("//")
			g.comment("", "Note: "+note)
		}
		g.p("var %s = stage.Move{", vars[i])
		g.p("\tID: %q,", move.ID)
		if move.Verb != "" {
			g.p("\tVerb: %q,", move.Verb)
		}
		if c, ok := classConsts[move.Class]; ok {
			g.p("\tClass: %s,", c)
		} else {
			g.p("\tClass: stage.MoveClass(%q),", string(move.Class))
		}
		if len(move.Args) > 0 {
			args := make([]string, len(move.Args))
			for j, a := range move.Args {
				args[j] = a.Name
			}
			g.p("\tArgs: %s,", goStrings(args))
		}
		if move.Say != "" {
			g.p("\tSay: %q,", move.Say)
		}
		if len(move.Claims) > 0 {
			g.p("\tClaims: %s,", goStrings(move.Claims))
		}
		if len(move.Objects) > 0 {
			g.p("\tObjects: %s,", goStrings(move.Objects))
		}
		g.p("}")
	}
	g.p("")
	g.p("// Moves are the spec's moves, as the director runs them.")
	g.p("var Moves = func() *stage.MoveSet {")
	g.p("\ts, err := stage.NewMoveSet(%s)", strings.Join(vars, ", "))
	g.p("\tif err != nil {")
	g.p("\t\tpanic(err)")
	g.p("\t}")
	g.p("\treturn s")
	g.p("}()")
	g.p("")
	g.p("// PromptLines are the line each cue is taught with, in the spec's order.")
	lines := spec.PromptLines()
	if len(lines) == 0 {
		g.p("var PromptLines = []string{}")
	} else {
		g.p("var PromptLines = []string{")
		for _, l := range lines {
			g.p("\t%q,", l)
		}
		g.p("}")
	}
	if len(spec.Slices) > 0 {
		g.slices()
	}
}

// args writes a move's argument struct, and its enum types.
func (g *goGen) args(move MoveSpec, typeName, base string) {
	type field struct{ name, typ, tag, doc string }
	var fields []field
	var enums []func()
	fieldNames := map[string]bool{}
	for _, a := range move.Args {
		fname := camel(a.Name)
		for i := 2; fieldNames[fname]; i++ {
			fname = camel(a.Name) + strconv.Itoa(i)
		}
		fieldNames[fname] = true
		typ := goScalars[a.Type]
		var enum []string
		isEnum := false
		switch {
		case a.Type == "array":
			item := "string"
			if a.Items != nil {
				item = goScalars[string(a.Items.Type)]
				if a.Items.Enum != nil {
					enum, isEnum = a.Items.Enum, true
				}
			}
			if isEnum {
				item = g.name(base + fname)
			}
			typ = "[]" + item
		case a.Enum != nil:
			enum, isEnum = a.Enum, true
			typ = g.name(base + fname)
		}
		if isEnum {
			enumType := strings.TrimPrefix(typ, "[]")
			arg := a.Name
			values := enum
			enums = append(enums, func() { g.enum(enumType, move.ID, arg, values) })
		}
		doc := a.Doc
		tag := a.Name
		switch {
		case a.Default != nil:
			doc = strings.TrimSpace(doc + "\n\nLeft out, it is " + defaultText(a.Default) + ".")
			if !strings.HasPrefix(typ, "[]") {
				typ = "*" + typ
			}
			tag += ",omitempty"
		case a.Optional:
			doc = strings.TrimSpace(doc + "\n\nOptional: it may be left out (nil).")
			if !strings.HasPrefix(typ, "[]") {
				typ = "*" + typ
			}
			tag += ",omitempty"
		}
		fields = append(fields, field{fname, typ, tag, doc})
	}
	g.p("")
	if len(move.Args) == 0 {
		g.p("// %s are the arguments of %s, which takes none.", typeName, move.ID)
		g.p("type %s struct{}", typeName)
	} else {
		g.p("// %s are the arguments of %s.", typeName, move.ID)
		g.p("type %s struct {", typeName)
		for _, f := range fields {
			if strings.TrimSpace(f.doc) != "" {
				g.comment("\t", f.doc)
			}
			g.p("\t%s %s `json:%s`", f.name, f.typ, strconv.Quote(f.tag))
		}
		g.p("}")
	}
	for _, e := range enums {
		e()
	}
}

// defaultText is a default value as JSON writes it.
func defaultText(v Value) string {
	b, err := pyjson.Dump(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// enum writes a string type with a constant per value.
func (g *goGen) enum(typeName, moveID, arg string, values []string) {
	g.p("")
	g.p("// %s is a value of %s's %s.", typeName, moveID, arg)
	g.p("type %s string", typeName)
	if len(values) > 0 {
		g.p("")
		g.p("// The values of %s, in the spec's order.", typeName)
		g.p("const (")
		for _, v := range values {
			g.p("\t%s %s = %q", g.name(typeName+valueName(v)), typeName, v)
		}
		g.p(")")
	}
	q := make([]string, len(values))
	for i, v := range values {
		q[i] = strconv.Quote(v)
	}
	g.p("")
	g.p("// JSONSchemaEnum returns the values of %s, in the spec's order", typeName)
	g.p("// (voqalize.JSONSchema reads it).")
	g.p("func (%s) JSONSchemaEnum() []any { return []any{%s} }", typeName, strings.Join(q, ", "))
}

// slices writes SliceID, its constants and ReadRequest (Python's SliceId
// and ReadRequest, whose docstring the model reads).
func (g *goGen) slices() {
	spec := g.spec
	g.p("")
	g.p("// SliceID is a slice of the page's state a read may name.")
	g.p("type SliceID string")
	g.p("")
	g.p("// The slices of the page's state, in the spec's order.")
	g.p("const (")
	var what []string
	for _, sl := range spec.Slices {
		if sl.Doc != "" {
			g.comment("\t", sl.ID+": "+sl.Doc)
			what = append(what, sl.ID+": "+sl.Doc)
		} else {
			what = append(what, sl.ID)
		}
		g.p("\t%s SliceID = %q", g.name("Slice"+camel(sl.ID)), sl.ID)
	}
	g.p(")")
	ids := make([]string, len(spec.Slices))
	for i, sl := range spec.Slices {
		ids[i] = strconv.Quote(sl.ID)
	}
	g.p("")
	g.p("// JSONSchemaEnum returns the slices' ids, in the spec's order")
	g.p("// (voqalize.JSONSchema reads it).")
	g.p("func (SliceID) JSONSchemaEnum() []any { return []any{%s} }", strings.Join(ids, ", "))
	desc := "Which part of their screen to read. " + strings.Join(what, "; ") + "."
	tag := "json:" + strconv.Quote("slice") + " jsonschema:" + strconv.Quote(desc)
	g.p("")
	g.p("// ReadRequest is what the read tool takes: the slice to read, from the brain's")
	g.p("// mirror.")
	g.p("type ReadRequest struct {")
	g.comment("\t", "Slice is "+strings.TrimSuffix(lowerFirst(desc), "."))
	g.p("\tSlice SliceID %s", goString(tag))
	g.p("}")
	g.p("")
	g.p("// JSONSchemaDescription is what the model reads about the request")
	g.p("// (voqalize.JSONSchema reads it).")
	g.p("func (ReadRequest) JSONSchemaDescription() string {")
	g.p("\treturn %q", "What the read tool takes: the slice to read, from the brain's mirror.")
	g.p("}")
}

func lowerFirst(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	return string(unicode.ToLower(r)) + s[size:]
}

// oneLine is s with its line breaks as spaces, for a // comment.
func oneLine(s string) string {
	return commentSafe(strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' }), " "))
}
