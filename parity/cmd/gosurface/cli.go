package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// CLIDir is the command whose flags gosurface lists, relative to the module.
const CLIDir = "cmd/voqalize"

// CLIRoot is the root command's name and id suffix (cli:voqalize).
const CLIRoot = "voqalize"

// cliFlagTypes maps the flag.FlagSet methods gosurface can read to the Go
// type written in the signature. Both forms are accepted: fs.<T>Var(&v,
// name, default, usage) and fs.<T>(name, default, usage).
var cliFlagTypes = map[string]string{
	"Bool": "bool", "BoolVar": "bool",
	"String": "string", "StringVar": "string",
	"Int": "int", "IntVar": "int",
	"Int64": "int64", "Int64Var": "int64",
	"Uint": "uint", "UintVar": "uint",
	"Uint64": "uint64", "Uint64Var": "uint64",
	"Float64": "float64", "Float64Var": "float64",
	"Duration": "time.Duration", "DurationVar": "time.Duration",
}

// cliOpaque are flag.FlagSet methods that define a flag whose type or
// default gosurface cannot read statically: always an error.
var cliOpaque = map[string]bool{"Var": true, "Func": true, "BoolFunc": true, "TextVar": true}

// cliFlag is one flag (with its aliases) of one command.
type cliFlag struct {
	names   []string // without dashes
	typ     string   // Go type
	def     string   // default as Go literal text, normalised
	usage   string
	target  string // the Var pointer expression, "" for fs.<T>(...)
	pos     token.Position
	command string
}

// PositionalDirective declares a positional argument of a command, which
// flag.FlagSet cannot: "//parity:positional <name> <nargs> <help>" in the
// comment directly above the line of the command's flag.NewFlagSet call.
const PositionalDirective = "//parity:positional"

// cliPositional is one //parity:positional directive.
type cliPositional struct {
	name    string // without the angle brackets
	nargs   string // argparse's nargs: "" (exactly one), ?, *, + or N >= 2
	help    string
	pos     token.Position
	command string
}

var positionalName = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// listCLI statically reads the non-test .go files of dir/cmd/voqalize
// (build constraints ignored) and returns its commands and flags, kinds
// cli_command and cli_flag (parity/CONTRACT.md, "CLI"). No such directory:
// no items. Rules:
//   - The root command is cli:voqalize; its value is the first sentence of
//     the package doc comment.
//   - Every flag.NewFlagSet("<name>", ...) with a literal name "voqalize" or
//     "voqalize <sub> ..." is a command, id cli:<name>, parent the name
//     without its last word (intermediate commands with no FlagSet of their
//     own are listed too, value ""). Its value is the first sentence of the
//     doc comment of the function that creates the FlagSet.
//   - Every fs.<T>Var(&v, name, default, usage) or fs.<T>(name, default,
//     usage) on a variable fs assigned from NewFlagSet in the same function
//     (or at package level), T one of Bool String Int Int64 Uint Uint64
//     Float64 Duration, with name and usage string literals (or + of them)
//     and default a literal (string, number, true/false, optionally
//     negated), is a flag: id cli:<command> --<longest name>, signature
//     "names=<-x,--name> type=<Go type> default=<literal>", value the first
//     sentence of usage as `flag` prints it (first backquotes removed).
//     Flags of one FlagSet with the same &v are one flag with several names
//     (they must agree on type and default).
//   - Anything else that defines a flag is an error, so a flag cannot be
//     missed: fs.Var/Func/BoolFunc/TextVar, a non-literal argument, the
//     package-level flag.<T>(...) (flag.CommandLine), or a flag-defining
//     call on a receiver that is not a NewFlagSet variable in scope.
//   - A positional argument is declared with a directive in the comment
//     directly above the line of its command's flag.NewFlagSet call:
//     "//parity:positional <name> <nargs> <help>", nargs 1 (exactly one),
//     ?, *, + or an integer N >= 2. It is a cli_flag, id cli:<command>
//     <name>, signature "" for 1 and "nargs=<nargs>" otherwise (as
//     surface.py renders an argparse positional), value the first sentence
//     of help. A directive anywhere else, or malformed, is an error.
func listCLI(dir string) ([]Item, error) {
	cdir := filepath.Join(dir, filepath.FromSlash(CLIDir))
	entries, err := os.ReadDir(cdir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(cdir, n), nil, parser.ParseComments)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}

	r := &cliReader{fset: fset, commands: map[string]string{}, pending: map[string][]cliPositional{}}
	rootDoc := ""
	for _, f := range files {
		if f.Doc != nil && rootDoc == "" {
			rootDoc = f.Doc.Text()
		}
		r.file(f)
	}
	for _, ps := range r.pending {
		for _, p := range ps {
			r.errs = append(r.errs, fmt.Sprintf("%s: %s is not in the comment directly above a flag.NewFlagSet call", p.pos, PositionalDirective))
		}
	}
	if len(r.errs) > 0 {
		slices.Sort(r.errs)
		return nil, fmt.Errorf("%s: CLI flags gosurface cannot read (declare each as fs.<Type>Var(&v, \"name\", <literal default>, \"usage\") or fs.<Type>(...) on a flag.NewFlagSet in the same function; parity/CONTRACT.md, \"CLI\"):\n  %s",
			CLIDir, strings.Join(r.errs, "\n  "))
	}

	cmds := map[string]string{"cli:" + CLIRoot: firstSentence(rootDoc)}
	for name, doc := range r.commands {
		if name != CLIRoot { // the root's value is the package doc
			cmds["cli:"+name] = doc
		}
	}
	for id := range cmds { // implied intermediate commands
		for p := cliParent(id); p != ""; p = cliParent(p) {
			if _, ok := cmds[p]; !ok {
				cmds[p] = ""
			}
		}
	}
	var items []Item
	for id, doc := range cmds {
		it := Item{ID: id, Kind: "cli_command", Value: doc}
		if p := cliParent(id); p != "" {
			it.Parent = &p
		}
		items = append(items, it)
	}

	flags, err := mergeAliases(r.flags)
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	for _, f := range flags {
		cid := "cli:" + f.command
		id := cid + " --" + f.names[len(f.names)-1]
		if ids[id] {
			return nil, fmt.Errorf("%s: flag --%s of %q declared twice", f.pos, f.names[len(f.names)-1], f.command)
		}
		ids[id] = true
		var dashed []string
		for _, n := range f.names {
			if len(n) == 1 {
				dashed = append(dashed, "-"+n)
			} else {
				dashed = append(dashed, "--"+n)
			}
		}
		items = append(items, Item{
			ID: id, Kind: "cli_flag", Parent: &cid,
			Signature: fmt.Sprintf("names=%s type=%s default=%s", strings.Join(dashed, ","), f.typ, f.def),
			Value:     firstSentence(unquoteUsage(f.usage)),
		})
	}
	for _, p := range r.positionals {
		cid := "cli:" + p.command
		id := cid + " <" + p.name + ">"
		if ids[id] {
			return nil, fmt.Errorf("%s: positional <%s> of %q declared twice", p.pos, p.name, p.command)
		}
		ids[id] = true
		sig := ""
		if p.nargs != "" {
			sig = "nargs=" + p.nargs
		}
		items = append(items, Item{ID: id, Kind: "cli_flag", Parent: &cid, Signature: sig, Value: firstSentence(p.help)})
	}
	slices.SortFunc(items, func(a, b Item) int { return strings.Compare(a.ID, b.ID) })
	return items, nil
}

// cliParent is the parent command id of a command id, "" for the root.
func cliParent(id string) string {
	i := strings.LastIndexByte(id, ' ')
	if i < 0 {
		return ""
	}
	return id[:i]
}

// mergeAliases folds flags of one command that share a Var target into one
// flag with several names (sorted shortest first), in source order.
func mergeAliases(in []cliFlag) ([]cliFlag, error) {
	var out []cliFlag
	byTarget := map[string]int{}
	for _, f := range in {
		key := f.command + "\x00" + f.target
		if i, ok := byTarget[key]; ok && f.target != "" {
			g := &out[i]
			if g.typ != f.typ || g.def != f.def {
				return nil, fmt.Errorf("%s: flag --%s is an alias of --%s (same %s) but its type or default differs", f.pos, f.names[0], g.names[0], f.target)
			}
			longest, n := g.names[len(g.names)-1], f.names[0]
			if len(n) > len(longest) || len(n) == len(longest) && n > longest { // the id's name's usage wins
				g.usage = f.usage
			}
			g.names = append(g.names, n)
			slices.SortFunc(g.names, func(a, b string) int {
				if len(a) != len(b) {
					return len(a) - len(b)
				}
				return strings.Compare(a, b)
			})
			continue
		}
		byTarget[key] = len(out)
		out = append(out, f)
	}
	return out, nil
}

type cliReader struct {
	fset     *token.FileSet
	commands map[string]string // command name -> doc first sentence
	flags    []cliFlag
	// pending are the positional directives not yet attached to a
	// FlagSet, by the "file:line" of the line below their comment.
	pending     map[string][]cliPositional
	positionals []cliPositional
	errs        []string
}

// lineKey is "file:line" of a position.
func lineKey(p token.Position) string { return fmt.Sprintf("%s:%d", p.Filename, p.Line) }

// directives records the file's //parity:positional directives in
// r.pending, keyed by the line below their comment group.
func (r *cliReader) directives(f *ast.File) {
	for _, g := range f.Comments {
		below := r.fset.Position(g.End())
		below.Line++
		for _, c := range g.List {
			if !strings.Contains(c.Text, "parity:positional") {
				continue
			}
			rest, ok := strings.CutPrefix(c.Text, PositionalDirective+" ")
			fields := strings.Fields(rest)
			if !ok || len(fields) < 3 {
				r.errorf(c, "write %s <name> <nargs> <help>", PositionalDirective)
				continue
			}
			name, nargs := fields[0], fields[1]
			if !positionalName.MatchString(name) {
				r.errorf(c, "positional name %q is not valid (lower-case letters, digits, - and _)", name)
				continue
			}
			switch n, err := strconv.Atoi(nargs); {
			case nargs == "1":
				nargs = ""
			case nargs == "?" || nargs == "*" || nargs == "+":
			case err == nil && n >= 2 && strconv.Itoa(n) == nargs:
			default:
				r.errorf(c, "positional nargs %q is not 1, ?, *, + or an integer >= 2", nargs)
				continue
			}
			help := strings.TrimSpace(rest)
			for range 2 { // drop name and nargs
				help = strings.TrimSpace(help[strings.IndexAny(help, " \t"):])
			}
			key := lineKey(below)
			r.pending[key] = append(r.pending[key], cliPositional{name: name, nargs: nargs, help: help, pos: r.pos(c)})
		}
	}
}

func (r *cliReader) errorf(n ast.Node, format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf("%s: %s", r.pos(n), fmt.Sprintf(format, args...)))
}

func (r *cliReader) pos(n ast.Node) token.Position {
	p := r.fset.Position(n.Pos())
	p.Filename = filepath.ToSlash(filepath.Join(CLIDir, filepath.Base(p.Filename)))
	return p
}

func (r *cliReader) file(f *ast.File) {
	flagPkg := ""
	for _, imp := range f.Imports {
		if p, _ := strconv.Unquote(imp.Path.Value); p == "flag" {
			flagPkg = "flag"
			if imp.Name != nil {
				flagPkg = imp.Name.Name
			}
		}
	}
	r.directives(f)
	if flagPkg == "" || flagPkg == "_" {
		return
	}
	// Package-level FlagSets are in scope everywhere in the file.
	global := map[string]string{}
	for _, d := range f.Decls {
		if g, ok := d.(*ast.GenDecl); ok {
			r.collectSets(g, flagPkg, global, "")
		}
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			local := map[string]string{}
			for k, v := range global {
				local[k] = v
			}
			doc := ""
			if d.Doc != nil {
				doc = firstSentence(d.Doc.Text())
			}
			if d.Body != nil {
				r.collectSets(d.Body, flagPkg, local, doc)
				r.collectFlags(d.Body, flagPkg, local)
			}
		case *ast.GenDecl:
			r.collectFlags(d, flagPkg, global)
		}
	}
}

// collectSets records every variable assigned flag.NewFlagSet(...) in n.
func (r *cliReader) collectSets(n ast.Node, flagPkg string, sets map[string]string, doc string) {
	ast.Inspect(n, func(n ast.Node) bool {
		var lhs []ast.Expr
		var rhs []ast.Expr
		switch n := n.(type) {
		case *ast.AssignStmt:
			lhs, rhs = n.Lhs, n.Rhs
		case *ast.ValueSpec:
			for _, id := range n.Names {
				lhs = append(lhs, id)
			}
			rhs = n.Values
		default:
			return true
		}
		for i, v := range rhs {
			call, ok := v.(*ast.CallExpr)
			if !ok || !isPkgCall(call, flagPkg, "NewFlagSet") {
				continue
			}
			name, ok := stringLit(call.Args[0])
			if len(call.Args) != 2 || !ok {
				r.errorf(call, "flag.NewFlagSet needs a string-literal command name")
				continue
			}
			if name != CLIRoot && !strings.HasPrefix(name, CLIRoot+" ") || strings.Contains(name, "  ") || strings.HasSuffix(name, " ") {
				r.errorf(call, "flag.NewFlagSet name %q must be %q or %q followed by its subcommand words", name, CLIRoot, CLIRoot)
				continue
			}
			id, ok := lhs[min(i, len(lhs)-1)].(*ast.Ident)
			if !ok || len(lhs) != len(rhs) {
				r.errorf(call, "assign flag.NewFlagSet to a plain variable (fs := flag.NewFlagSet(...))")
				continue
			}
			if _, dup := r.commands[name]; dup {
				r.errorf(call, "command %q has two FlagSets", name)
				continue
			}
			r.commands[name] = doc
			sets[id.Name] = name
			key := lineKey(r.fset.Position(call.Pos()))
			for _, p := range r.pending[key] {
				p.command = name
				r.positionals = append(r.positionals, p)
			}
			delete(r.pending, key)
		}
		return true
	})
}

// collectFlags reads every flag-defining call in n.
func (r *cliReader) collectFlags(n ast.Node, flagPkg string, sets map[string]string) {
	ast.Inspect(n, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == flagPkg && sel.Sel.Name == "CommandLine" {
				r.errorf(sel, "flag.CommandLine is not read: define flags on a flag.NewFlagSet")
			}
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		method := sel.Sel.Name
		typ, known := cliFlagTypes[method]
		if !known && !cliOpaque[method] {
			return true
		}
		recv, _ := sel.X.(*ast.Ident)
		switch {
		case recv != nil && recv.Name == flagPkg:
			r.errorf(call, "flag.%s defines a flag on flag.CommandLine: define it on a flag.NewFlagSet", method)
			return true
		case recv != nil && sets[recv.Name] != "":
		default:
			// A flag-defining name with a flag's argument count on something
			// that is not a FlagSet in scope (a *flag.FlagSet parameter, a
			// field): gosurface cannot tell which command it belongs to.
			if len(call.Args) >= 3 {
				r.errorf(call, "%s.%s(...): the receiver is not a flag.NewFlagSet variable of this function", exprText(sel.X), method)
			}
			return true
		}
		command := sets[recv.Name]
		if cliOpaque[method] {
			r.errorf(call, "%s.%s: type and default cannot be read statically; use a typed <Type>Var", recv.Name, method)
			return true
		}
		args := call.Args
		target := ""
		if strings.HasSuffix(method, "Var") {
			if len(args) != 4 {
				r.errorf(call, "%s.%s needs 4 arguments", recv.Name, method)
				return true
			}
			target = exprText(args[0])
			args = args[1:]
		} else if len(args) != 3 {
			r.errorf(call, "%s.%s needs 3 arguments", recv.Name, method)
			return true
		}
		name, ok1 := stringLit(args[0])
		usage, ok2 := stringLit(args[2])
		def, ok3 := defaultLit(args[1], typ)
		if !ok1 || !ok2 || !ok3 {
			r.errorf(call, "%s.%s: name, default and usage must be literals (name %v, default %v, usage %v)", recv.Name, method, ok1, ok3, ok2)
			return true
		}
		if name == "" || strings.HasPrefix(name, "-") || strings.ContainsAny(name, "= \t") {
			r.errorf(call, "flag name %q is not valid", name)
			return true
		}
		r.flags = append(r.flags, cliFlag{
			names: []string{name}, typ: typ, def: def, usage: usage,
			target: target, pos: r.pos(call), command: command,
		})
		return true
	})
}

func isPkgCall(call *ast.CallExpr, pkg, fn string) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != fn {
		return false
	}
	x, ok := sel.X.(*ast.Ident)
	return ok && x.Name == pkg && len(call.Args) > 0
}

// stringLit is the value of a string literal or a + concatenation of them.
func stringLit(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(e.Value)
		return s, err == nil
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		a, ok1 := stringLit(e.X)
		b, ok2 := stringLit(e.Y)
		return a + b, ok1 && ok2
	case *ast.ParenExpr:
		return stringLit(e.X)
	}
	return "", false
}

// defaultLit renders a literal default for a flag of Go type typ:
// strings re-quoted ("..."), bools true/false, numbers as written (an
// optional leading minus; a float written without a dot gets ".0").
func defaultLit(e ast.Expr, typ string) (string, bool) {
	switch typ {
	case "string":
		s, ok := stringLit(e)
		return strconv.Quote(s), ok
	case "bool":
		id, ok := e.(*ast.Ident)
		if !ok || (id.Name != "true" && id.Name != "false") {
			return "", false
		}
		return id.Name, true
	}
	neg := ""
	if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.SUB {
		neg, e = "-", u.X
	}
	lit, ok := e.(*ast.BasicLit)
	if !ok || (lit.Kind != token.INT && lit.Kind != token.FLOAT) {
		return "", false
	}
	if neg != "" && strings.HasPrefix(typ, "uint") {
		return "", false
	}
	text := strings.ReplaceAll(lit.Value, "_", "")
	if typ == "float64" {
		v, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return "", false
		}
		text = strconv.FormatFloat(v, 'g', -1, 64)
		if !strings.ContainsAny(text, ".eE") {
			text += ".0"
		}
		return neg + text, true
	}
	if lit.Kind != token.INT {
		return "", false
	}
	v, err := strconv.ParseInt(text, 0, 64)
	if err != nil {
		u, err2 := strconv.ParseUint(text, 0, 64)
		if err2 != nil {
			return "", false
		}
		return strconv.FormatUint(u, 10), true
	}
	if neg != "" {
		v = -v
	}
	return strconv.FormatInt(v, 10), true
}

// exprText is short source text for an expression in messages and as an
// alias key.
func exprText(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return exprText(e.X) + "." + e.Sel.Name
	case *ast.UnaryExpr:
		return e.Op.String() + exprText(e.X)
	case *ast.StarExpr:
		return "*" + exprText(e.X)
	case *ast.ParenExpr:
		return "(" + exprText(e.X) + ")"
	case *ast.IndexExpr:
		return exprText(e.X) + "[" + exprText(e.Index) + "]"
	case *ast.BasicLit:
		return e.Value
	}
	return fmt.Sprintf("%T", e)
}

// unquoteUsage removes the first pair of backquotes, as flag.UnquoteUsage
// does when it prints the usage (the quoted word is the value's name).
func unquoteUsage(usage string) string {
	i := strings.IndexByte(usage, '`')
	if i < 0 {
		return usage
	}
	j := strings.IndexByte(usage[i+1:], '`')
	if j < 0 {
		return usage
	}
	return usage[:i] + usage[i+1:i+1+j] + usage[i+2+j:]
}

var sentenceEnd = regexp.MustCompile(`[.!?]\s`)

// firstSentence collapses whitespace and cuts after the first ., ! or ?
// that a space follows, as surface.py's first_sentence does.
func firstSentence(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if loc := sentenceEnd.FindStringIndex(s); loc != nil {
		return s[:loc[0]+1]
	}
	return s
}
