package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// cliFlag is a CLI flag's signature after normalisation
// (parity/CONTRACT.md, "CLI"): what a `same` cli_flag entry must agree on.
type cliFlag struct {
	Names []string // without dashes, shortest first; nil for a positional
	Type  string   // bool, str, int, uint, float, duration, or Python's type name
	Def   string   // canonical default; "" for the type's zero/unset value
	// Positional is a positional argument: no names, only Nargs.
	Positional bool
	Nargs      string // argparse's nargs, "1" for its default (exactly one)
}

// String renders the normalised type and default: "float = 5.0", "str",
// "bool", `str = "AppEvent"`; a positional is "positional nargs=?".
func (f cliFlag) String() string {
	if f.Positional {
		return "positional nargs=" + f.Nargs
	}
	if f.Def == "" {
		return f.Type
	}
	return f.Type + " = " + f.Def
}

// pyCLIType and goCLIType map each side's type name to the normalised one.
var (
	pyCLIType = map[string]string{"str": "str", "int": "int", "float": "float", "bool": "bool"}
	goCLIType = map[string]string{
		"string": "str", "bool": "bool", "int": "int", "int64": "int",
		"uint": "uint", "uint64": "uint", "float64": "float", "time.Duration": "duration",
	}
)

// compareCLIFlag returns why a Python and a Go cli_flag signature are not
// the same after normalisation, "" when they are.
func compareCLIFlag(pySig, goSig string) string {
	p, err := normPythonFlag(pySig)
	if err != nil {
		return fmt.Sprintf("python signature %q: %v", pySig, err)
	}
	g, err := normGoFlag(goSig)
	if err != nil {
		return fmt.Sprintf("go signature %q: %v", goSig, err)
	}
	var diffs []string
	if p.Positional || g.Positional {
		if p.String() != g.String() {
			diffs = append(diffs, fmt.Sprintf("python %s, go %s", p.positionalOrFlag(), g.positionalOrFlag()))
		}
		return strings.Join(diffs, "; ")
	}
	if p.String() != g.String() {
		diffs = append(diffs, fmt.Sprintf("type/default: python %s, go %s", p, g))
	}
	if !slices.Equal(p.Names, g.Names) {
		diffs = append(diffs, fmt.Sprintf("names: python %s, go %s", strings.Join(p.Names, ","), strings.Join(g.Names, ",")))
	}
	return strings.Join(diffs, "; ")
}

// positionalOrFlag names a positional by its nargs and a flag by its names.
func (f cliFlag) positionalOrFlag() string {
	if f.Positional {
		return f.String()
	}
	return "flag " + strings.Join(f.Names, ",") + " " + f.String()
}

// positional normalises a signature with no names= (a positional) whose
// other fields are in f: nargs (absent: argparse's default, exactly one) and
// the keys in ignore. Anything else has no gosurface equivalent.
func positional(f map[string]string, ignore ...string) (cliFlag, error) {
	out := cliFlag{Positional: true, Nargs: "1"}
	if n, ok := f["nargs"]; ok {
		switch v, err := strconv.Atoi(n); {
		case n == "?" || n == "*" || n == "+":
		case err == nil && v >= 2 && strconv.Itoa(v) == n:
		default: // argparse's 1 (a list of one), REMAINDER, ...
			return cliFlag{}, fmt.Errorf("positional nargs %s has no gosurface equivalent", n)
		}
		out.Nargs = n
	}
	delete(f, "nargs")
	for _, k := range ignore {
		delete(f, k)
	}
	if len(f) > 0 {
		return cliFlag{}, fmt.Errorf("positional with %s has no gosurface equivalent", strings.Join(sortedKeys(f), ", "))
	}
	return out, nil
}

// sigFields splits "k=v k=v flag" (values have no spaces, except a quoted
// default, which runs to the end and is always last).
func sigFields(sig string) (map[string]string, error) {
	out := map[string]string{}
	rest := strings.TrimSpace(sig)
	for rest != "" {
		var tok string
		if strings.HasPrefix(rest, "default=") {
			tok, rest = rest, ""
		} else {
			tok, rest, _ = strings.Cut(rest, " ")
		}
		k, v, ok := strings.Cut(tok, "=")
		if !ok {
			k, v = tok, ""
		}
		if _, dup := out[k]; dup {
			return nil, fmt.Errorf("repeated %s", k)
		}
		out[k] = v
		rest = strings.TrimSpace(rest)
	}
	return out, nil
}

func flagNames(v string) ([]string, error) {
	if v == "" {
		return nil, fmt.Errorf("no names (a positional argument is not a flag)")
	}
	var names []string
	for _, n := range strings.Split(v, ",") {
		n = strings.TrimLeft(n, "-")
		if n == "" {
			return nil, fmt.Errorf("empty name in %q", v)
		}
		names = append(names, n)
	}
	slices.SortFunc(names, func(a, b string) int {
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	})
	return names, nil
}

// normPythonFlag normalises surface.py's flag_signature. Only what a Go
// `flag` flag can express normalises: action store (with a type of str,
// int or float, absent = str), store_true or store_false; metavar is
// ignored (help text only). nargs (other than store_true's 0), choices,
// required and any other action are errors. A positional (no names=)
// normalises to its nargs; besides it only metavar, type=str and
// default=None are allowed (what a //parity:positional directive can say).
func normPythonFlag(sig string) (cliFlag, error) {
	f, err := sigFields(sig)
	if err != nil {
		return cliFlag{}, err
	}
	if _, ok := f["names"]; !ok {
		if t, ok := f["type"]; ok && t != "str" {
			return cliFlag{}, fmt.Errorf("positional of type %s has no gosurface equivalent", t)
		}
		if d, ok := f["default"]; ok && d != "None" {
			return cliFlag{}, fmt.Errorf("positional with default %s has no gosurface equivalent", d)
		}
		return positional(f, "metavar", "type", "default")
	}
	names, err := flagNames(f["names"])
	if err != nil {
		return cliFlag{}, err
	}
	delete(f, "names")
	delete(f, "metavar")
	out := cliFlag{Names: names}
	action, hasAction := f["action"]
	delete(f, "action")
	def, hasDef := f["default"]
	delete(f, "default")
	switch {
	case !hasAction:
		t := f["type"]
		delete(f, "type")
		if t == "" {
			t = "str"
		}
		nt, ok := pyCLIType[t]
		if !ok || nt == "bool" {
			return cliFlag{}, fmt.Errorf("type %s has no Go flag type", t)
		}
		out.Type = nt
	case action == "storetrue" || action == "storefalse":
		if f["nargs"] != "0" {
			return cliFlag{}, fmt.Errorf("action %s with nargs %q", action, f["nargs"])
		}
		delete(f, "nargs")
		out.Type = "bool"
		if !hasDef { // surface.py omits store_true's default False
			def, hasDef = map[string]string{"storetrue": "False", "storefalse": "True"}[action], true
		}
	default:
		return cliFlag{}, fmt.Errorf("action %s has no Go flag equivalent", action)
	}
	if len(f) > 0 {
		keys := sortedKeys(f)
		return cliFlag{}, fmt.Errorf("%s has no Go flag equivalent", strings.Join(keys, ", "))
	}
	if !hasDef || def == "None" {
		// Unset: a str or bool flag's zero value; a number has no "unset" in Go.
		if out.Type != "str" && out.Type != "bool" {
			out.Def = "None"
		}
		return out, nil
	}
	out.Def, err = normDefault(out.Type, def, pyLiteral)
	return out, err
}

// normGoFlag normalises gosurface's "names=... type=<Go type> default=<lit>",
// or a positional's "" or "nargs=<nargs>".
func normGoFlag(sig string) (cliFlag, error) {
	f, err := sigFields(sig)
	if err != nil {
		return cliFlag{}, err
	}
	if _, ok := f["names"]; !ok {
		return positional(f)
	}
	names, err := flagNames(f["names"])
	if err != nil {
		return cliFlag{}, err
	}
	t, ok := goCLIType[f["type"]]
	if !ok {
		return cliFlag{}, fmt.Errorf("unknown type %q", f["type"])
	}
	def, ok := f["default"]
	if !ok || len(f) != 3 {
		return cliFlag{}, fmt.Errorf("want exactly names=, type= and default=")
	}
	out := cliFlag{Names: names, Type: t}
	out.Def, err = normDefault(t, def, goLiteral)
	return out, err
}

// normDefault renders a default canonically for type t: "" for a str's ""
// and a bool's false (the zero value, which is also "unset"); strings as Go
// quoted strings; bools true; ints and durations in base 10; floats with
// strconv 'g' formatting and at least one decimal ("5.0").
func normDefault(t, lit string, unquote func(string) (string, bool)) (string, error) {
	bad := func() (string, error) { return "", fmt.Errorf("default %s is not a %s literal", lit, t) }
	switch t {
	case "str":
		s, ok := unquote(lit)
		if !ok {
			return bad()
		}
		if s == "" {
			return "", nil
		}
		return strconv.Quote(s), nil
	case "bool":
		switch strings.ToLower(lit) {
		case "true":
			return "true", nil
		case "false":
			return "", nil
		}
		return bad()
	case "float":
		v, err := strconv.ParseFloat(lit, 64)
		if err != nil {
			return bad()
		}
		s := strconv.FormatFloat(v, 'g', -1, 64)
		if !strings.ContainsAny(s, ".eEIN") {
			s += ".0"
		}
		return s, nil
	default: // int, uint, duration
		v, err := strconv.ParseInt(lit, 0, 64)
		if err != nil {
			u, err := strconv.ParseUint(lit, 0, 64)
			if err != nil {
				return bad()
			}
			return strconv.FormatUint(u, 10), nil
		}
		return strconv.FormatInt(v, 10), nil
	}
}

// goLiteral unquotes a Go string literal.
func goLiteral(s string) (string, bool) {
	v, err := strconv.Unquote(s)
	return v, err == nil
}

// pyLiteral unquotes a Python repr() of a str: '...' or "...", with the
// backslash escapes repr writes.
func pyLiteral(s string) (string, bool) {
	if len(s) < 2 || s[0] != s[len(s)-1] || (s[0] != '\'' && s[0] != '"') {
		return "", false
	}
	body := s[1 : len(s)-1]
	if s[0] == '\'' { // to Go syntax: \' -> ', " -> \"
		body = strings.ReplaceAll(body, `\'`, `'`)
		var b strings.Builder
		for i := 0; i < len(body); i++ {
			switch {
			case body[i] == '\\' && i+1 < len(body):
				b.WriteByte(body[i])
				b.WriteByte(body[i+1])
				i++
			case body[i] == '"':
				b.WriteString(`\"`)
			default:
				b.WriteByte(body[i])
			}
		}
		body = b.String()
	}
	return goLiteral(`"` + body + `"`)
}
