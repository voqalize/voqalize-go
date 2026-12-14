package stage

import "github.com/voqalize/voqalize-go/wire"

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
	panic("voqalize: not implemented")
}

// RenderJSON returns the page's half for a page with no build step:
// PageSpec as json.dumps(indent=2, ensure_ascii=False) writes it, then a
// newline, byte for byte Python's render_json.
func RenderJSON(spec *StageSpec) string {
	panic("voqalize: not implemented")
}

// RenderTypeScript returns the page's half: PageSpec, handed to
// defineScene, byte for byte Python's render_typescript. source names the
// spec file and command the command that regenerates the output, for the
// file's header.
func RenderTypeScript(spec *StageSpec, source, command string) string {
	panic("voqalize: not implemented")
}

// RenderPrompt returns the line each cue is taught with, one per line (each
// ending in a newline; "" for none), byte for byte Python's render_prompt.
func RenderPrompt(spec *StageSpec) string {
	panic("voqalize: not implemented")
}

// RenderGo returns the brain's half as a Go file of package pkg ("" for the
// spec's id): an argument struct per move, a Move variable per move, the
// MoveSet, the prompt's lines, the spec itself and its hash, formatted as
// gofmt formats it. source names the spec file and command the command that
// regenerates it, for the file's "Code generated ... DO NOT EDIT." header.
func RenderGo(spec *StageSpec, pkg, source, command string) string {
	panic("voqalize: not implemented")
}
