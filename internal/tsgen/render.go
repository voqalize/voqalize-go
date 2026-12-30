package tsgen

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/voqalize/voqalize-go/internal/pyjson"
)

// Options says what to generate and how to name it.
type Options struct {
	// Dir is where `go list` runs ("" = the current directory).
	Dir string
	// UnionName names the action union (Python's --union-name, default
	// "UiAction"); EventUnionName the event union (--event-union-name,
	// default "AppEvent").
	UnionName      string
	EventUnionName string
	// Source and Command are what the header says the file was generated
	// from and how to regenerate it.
	Source  string
	Command string
}

// Result is the generated file and what it holds.
type Result struct {
	Text    string
	Actions int
	Events  int
}

// ErrNothing is returned when the package declares no actions or events.
var ErrNothing = errors.New("no Action or AppEvent types")

// LoadError is a package that could not be loaded or type-checked.
type LoadError struct{ Err error }

func (e *LoadError) Error() string { return e.Err.Error() }
func (e *LoadError) Unwrap() error { return e.Err }

// Generate reads the package pattern names and returns its TypeScript.
func Generate(pattern string, opts Options) (*Result, error) {
	l, err := load(opts.Dir, pattern)
	if err != nil {
		return nil, &LoadError{err}
	}
	actions, events, err := l.collect()
	if err != nil {
		return nil, err
	}
	if len(actions) == 0 && len(events) == 0 {
		return nil, ErrNothing
	}
	if opts.UnionName == "" {
		opts.UnionName = "UiAction"
	}
	if opts.EventUnionName == "" {
		opts.EventUnionName = "AppEvent"
	}
	text, err := render(newConverter(l), actions, events, opts)
	if err != nil {
		return nil, err
	}
	return &Result{Text: text, Actions: len(actions), Events: len(events)}, nil
}

// ── Python's cli.py, ported ───────────────────────────────────────────────────

var (
	tsIdent       = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)
	role          = regexp.MustCompile(":[a-z:]+:`~?([^`]+)`")
	camelBoundary = regexp.MustCompile(`(.)([A-Z][a-z]+)`)
	lowerUpper    = regexp.MustCompile(`([a-z0-9])([A-Z])`)
)

var scalars = map[string]string{
	"string":  "string",
	"integer": "number",
	"number":  "number",
	"boolean": "boolean",
	"null":    "null",
	"object":  "Record<string, unknown>",
	"array":   "unknown[]",
}

// snakeCase is Python's actions._snake_case: OpenItinerary → open_itinerary,
// OpenURL → open_url.
func snakeCase(name string) string {
	name = camelBoundary.ReplaceAllString(name, "${1}_${2}")
	return strings.ToLower(lowerUpper.ReplaceAllString(name, "${1}_${2}"))
}

// lit is _lit: a value as a TypeScript literal, single-quoted when it can be.
func lit(v any) string {
	if s, ok := v.(string); ok && !strings.ContainsAny(s, `'\`) {
		return "'" + s + "'"
	}
	b, err := pyjson.Dump(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// isPySpace is Python's str.isspace for one rune.
func isPySpace(r rune) bool {
	return unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f)
}

// splitLines is Python's str.splitlines.
func splitLines(s string) []string {
	var lines []string
	start := 0
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		switch rs[i] {
		case '\n', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
		case '\r':
			if i+1 < len(rs) && rs[i+1] == '\n' {
				lines = append(lines, string(rs[start:i]))
				i++
				start = i + 1
				continue
			}
		default:
			continue
		}
		lines = append(lines, string(rs[start:i]))
		start = i + 1
	}
	if start < len(rs) {
		lines = append(lines, string(rs[start:]))
	}
	return lines
}

// doc is _doc: a description as JSDoc.
func doc(text, indent string) []string {
	if text == "" {
		return nil
	}
	body := strings.ReplaceAll(role.ReplaceAllString(text, "`${1}`"), "``", "`")
	body = strings.TrimFunc(strings.ReplaceAll(body, "*/", "*​/"), isPySpace)
	lines := splitLines(body)
	if len(lines) == 1 {
		return []string{indent + "/** " + lines[0] + " */"}
	}
	out := []string{indent + "/**"}
	for _, line := range lines {
		out = append(out, strings.TrimRightFunc(indent+" * "+line, isPySpace))
	}
	return append(out, indent+" */")
}

// union is _union: the parts, each once, or "unknown".
func union(parts []string) string {
	var seen []string
	for _, p := range parts {
		if !slices.Contains(seen, p) {
			seen = append(seen, p)
		}
	}
	if len(seen) == 0 {
		return "unknown"
	}
	return strings.Join(seen, " | ")
}

// tsType is _ts_type: one schema node as a TypeScript type.
func tsType(n *node) string {
	if n.ref != "" {
		return n.ref
	}
	if len(n.enum) > 0 {
		parts := make([]string, len(n.enum))
		for i, v := range n.enum {
			parts[i] = lit(v)
		}
		return union(parts)
	}
	if len(n.anyOf) > 0 {
		parts := make([]string, len(n.anyOf))
		for i, m := range n.anyOf {
			parts[i] = tsType(m)
		}
		return union(parts)
	}
	switch n.typ {
	case "array":
		if n.items == nil {
			return "unknown[]"
		}
		inner := tsType(n.items)
		if strings.Contains(inner, "|") {
			return "(" + inner + ")[]"
		}
		return inner + "[]"
	case "object":
		if n.addl != nil {
			return "Record<string, " + tsType(n.addl) + ">"
		}
		return "Record<string, unknown>"
	}
	if s, ok := scalars[n.typ]; ok {
		return s
	}
	return "unknown"
}

// declare is _declare: one def as an exported type. Python reads required
// only for a shape only events reach; Go's is the json tag's (see the package
// doc), and a field with a default tag is one the sender always writes only in
// a shape an action reaches (sent). A field no sender may fill is left out of a
// shape only events reach. Python writes a shape both reach twice, with it and
// without; here it is one, where the field is optional.
func declare(name string, d *node, sent, received bool) []string {
	out := doc(d.desc, "")
	if !d.model {
		rendered := tsType(d)
		if d.typ == "object" {
			rendered = "Record<string, never>"
		}
		return append(out, "export type "+name+" = "+rendered+";")
	}
	props := slices.DeleteFunc(slices.Clone(d.props), func(p prop) bool { return p.unfilled && !sent })
	if len(props) == 0 {
		return append(out, "export type "+name+" = Record<string, never>;")
	}
	out = append(out, "export interface "+name+" {")
	for i, p := range props {
		if i > 0 {
			out = append(out, "")
		}
		out = append(out, doc(p.schema.desc, "  ")...)
		opt := "?"
		if p.required && (sent || !p.defaulted) && !(p.unfilled && received) {
			opt = ""
		}
		out = append(out, "  "+propName(p.name)+opt+": "+tsType(p.schema)+";")
	}
	return append(out, "}")
}

func propName(name string) string {
	if tsIdent.MatchString(name) {
		return name
	}
	b, _ := pyjson.Dump(name) // json.dumps: always double quotes
	return string(b)
}

// render is _render: the whole file.
func render(c *converter, actions, events []message, opts Options) (string, error) {
	named := func(msgs []message) ([]string, error) {
		var names []string
		for _, m := range msgs {
			n, err := c.named(m.named)
			if err != nil {
				return nil, err
			}
			names = append(names, n.ref)
		}
		return names, nil
	}
	actionNames, err := named(actions)
	if err != nil {
		return "", err
	}
	eventNames, err := named(events)
	if err != nil {
		return "", err
	}
	// The shapes an action reaches, and those an event does.
	sent, received := map[string]bool{}, map[string]bool{}
	var reach func(reached map[string]bool, names []string, sending bool)
	reach = func(reached map[string]bool, names []string, sending bool) {
		for _, name := range names {
			if !reached[name] {
				reached[name] = true
				reach(reached, refs(c.defs[name], sending), sending)
			}
		}
	}
	reach(sent, actionNames, true)
	reach(received, eventNames, false)

	tops := append(slices.Clone(actionNames), eventNames...)
	var nested []string
	for name := range c.defs {
		if (sent[name] || received[name]) && !slices.Contains(tops, name) {
			nested = append(nested, name)
		}
	}
	slices.Sort(nested)

	lines := []string{
		"// Generated from " + opts.Source + " by `voqalize types`. Do not edit — regenerate with:",
		"//   " + opts.Command,
		"//",
		"// Every field of an action is present on the wire, `null` included, so nothing",
		"// there is optional and no runtime validation is needed to narrow on `command`.",
		"",
	}
	for _, name := range tops {
		lines = append(lines, declare(name, c.defs[name], sent[name], received[name])...)
		lines = append(lines, "")
	}
	if len(nested) > 0 {
		lines = append(lines, "// ── Shapes used by the messages above ──────────────────────────────", "")
		for _, name := range nested {
			lines = append(lines, declare(name, c.defs[name], sent[name], received[name])...)
			lines = append(lines, "")
		}
	}

	if len(actions) > 0 {
		u := opts.UnionName
		plural := strings.ToUpper(snakeCase(u)) + "_COMMANDS"
		lines = append(lines,
			"/** Everything the brain can put on screen, discriminated by `command`. */",
			"export type "+u+" =")
		for i, a := range actions {
			lines = append(lines, "  | { command: "+lit(a.wire)+"; payload: "+actionNames[i]+" }")
		}
		lines[len(lines)-1] += ";"
		lines = append(lines,
			"",
			"export type "+u+"Command = "+u+"['command'];",
			"",
			"export const "+plural+": readonly "+u+"Command[] = [")
		for _, a := range actions {
			lines = append(lines, "  "+lit(a.wire)+",")
		}
		lines = append(lines,
			"];",
			"",
			"const _known = new Set<string>("+plural+");",
			"",
			"/**",
			" * Narrow a `ui-command` off the wire. Returns null for a command this file",
			" * does not declare — a page and a brain ship separately, and an older page",
			" * receiving a newer action should ignore it, not throw.",
			" */",
			"export function as"+u+"(command: string, payload: unknown): "+u+" | null {",
			"  return _known.has(command) ? ({ command, payload } as "+u+") : null;",
			"}",
			"",
			"/**",
			" * Call this in a `switch`'s default arm. Adding an action then fails to",
			" * compile here until the new case is handled — which is the whole point of",
			" * generating this file.",
			" */",
			"export function unhandled"+u+"(action: never): never {",
			"  throw new Error(`Unhandled action: ${JSON.stringify(action)}`);",
			"}",
			"",
		)
	}

	if len(events) > 0 {
		u := opts.EventUnionName
		plural := strings.ToUpper(snakeCase(u)) + "_NAMES"
		lines = append(lines,
			"/** Everything the person can do on screen, discriminated by `event`. */",
			"export type "+u+" =")
		for i, e := range events {
			lines = append(lines, "  | { event: "+lit(e.wire)+"; payload: "+eventNames[i]+" }")
		}
		lines[len(lines)-1] += ";"
		lines = append(lines,
			"",
			"export type "+u+"Name = "+u+"['event'];",
			"",
			"export const "+plural+": readonly "+u+"Name[] = [")
		for _, e := range events {
			lines = append(lines, "  "+lit(e.wire)+",")
		}
		lines = append(lines,
			"];",
			"",
			"/**",
			" * Send one thing the person did. `send` is a pipecat client's `sendUIEvent`,",
			" * or null before the call connects — a gesture made off-call is dropped,",
			" * which is right: there is no brain that missed it.",
			" *",
			" * The name picks the payload type, so a field renamed in Python stops",
			" * compiling here rather than arriving as a shape the brain discards.",
			" */",
			"export function send"+u+"(",
			"  send: ((event: string, payload?: unknown) => void) | null | undefined,",
			"  event: "+u+",",
			"): void {",
			"  send?.(event.event, event.payload);",
			"}",
			"",
		)
	}
	return strings.Join(lines, "\n"), nil
}
