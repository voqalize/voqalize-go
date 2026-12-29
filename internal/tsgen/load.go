package tsgen

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// sdkPath is the SDK's root package, whose Dispatch, ActionPayload and
// NewAppEvents mark actions and events. Tests point it at a fake.
var sdkPath = "github.com/voqalize/voqalize-go"

// The methods and directives that mark a type (see the package doc).
const (
	actionNameMethod = "ActionName"
	eventNameMethod  = "EventName"
	actionDirective  = "//voqalize:action"
	eventDirective   = "//voqalize:event"
	nodocDirective   = "//voqalize:nodoc"
)

// listedPkg is one package as `go list -json` describes it.
type listedPkg struct {
	ImportPath string
	Name       string
	Dir        string
	Export     string
	GoFiles    []string
	CgoFiles   []string
	Standard   bool
	DepOnly    bool
	ImportMap  map[string]string
	Error      *struct{ Err string }
	DepsErrors []*struct{ Err string }
}

// loaded is the package under generation, type-checked, with what is needed
// to read the doc comments of the packages it reaches.
type loaded struct {
	fset   *token.FileSet
	pkg    *types.Package
	info   *types.Info
	files  []*ast.File
	listed map[string]*listedPkg // by import path
	parsed map[string][]*ast.File
	pkgs   map[string]*types.Package // every package reachable from pkg
}

// load lists pattern (exactly one package) with its dependencies' export
// data and type-checks it.
func load(dir, pattern string) (*loaded, error) {
	cmd := exec.Command("go", "list", "-e", "-export", "-deps",
		"-json=ImportPath,Name,Dir,Export,GoFiles,CgoFiles,Standard,DepOnly,ImportMap,Error,DepsErrors",
		"--", pattern)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, errors.New(msg)
	}
	l := &loaded{fset: token.NewFileSet(), listed: map[string]*listedPkg{}, parsed: map[string][]*ast.File{}}
	var roots []*listedPkg
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		p := new(listedPkg)
		if err := dec.Decode(p); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("reading go list: %w", err)
		}
		l.listed[p.ImportPath] = p
		if !p.DepOnly {
			roots = append(roots, p)
		}
	}
	switch {
	case len(roots) == 0:
		return nil, errors.New("matched no packages")
	case len(roots) > 1:
		return nil, fmt.Errorf("names %d packages; name one", len(roots))
	}
	root := roots[0]
	if root.Error != nil {
		return nil, errors.New(strings.TrimSpace(root.Error.Err))
	}
	for _, e := range root.DepsErrors {
		return nil, errors.New(strings.TrimSpace(e.Err))
	}
	if len(root.CgoFiles) > 0 {
		return nil, errors.New("a cgo package cannot be read")
	}
	if len(root.GoFiles) == 0 {
		return nil, errors.New("no Go files")
	}

	for _, name := range root.GoFiles {
		f, err := parser.ParseFile(l.fset, filepath.Join(root.Dir, name), nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		l.files = append(l.files, f)
	}
	lookup := func(path string) (io.ReadCloser, error) {
		if m, ok := root.ImportMap[path]; ok {
			path = m
		}
		p := l.listed[path]
		if p == nil || p.Export == "" {
			return nil, fmt.Errorf("no export data for %s", path)
		}
		return os.Open(p.Export)
	}
	var typeErrs []string
	conf := types.Config{
		Importer: importer.ForCompiler(l.fset, "gc", lookup),
		Error: func(err error) {
			if len(typeErrs) < 10 {
				typeErrs = append(typeErrs, err.Error())
			}
		},
	}
	l.info = &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
	}
	l.pkg, _ = conf.Check(root.ImportPath, l.fset, l.files, l.info)
	if len(typeErrs) > 0 {
		return nil, errors.New(strings.Join(typeErrs, "\n"))
	}
	l.pkgs = map[string]*types.Package{}
	var walk func(p *types.Package)
	walk = func(p *types.Package) {
		if _, ok := l.pkgs[p.Path()]; ok {
			return
		}
		l.pkgs[p.Path()] = p
		for _, q := range p.Imports() {
			walk(q)
		}
	}
	walk(l.pkg)
	return l, nil
}

// filesOf returns the parsed files of the package at path (the root's, or a
// dependency's, parsed on first use); nil when it cannot be read.
func (l *loaded) filesOf(path string) []*ast.File {
	if path == l.pkg.Path() {
		return l.files
	}
	if fs, ok := l.parsed[path]; ok {
		return fs
	}
	var files []*ast.File
	if p := l.listed[path]; p != nil {
		for _, name := range p.GoFiles {
			f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(p.Dir, name), nil, parser.ParseComments|parser.SkipObjectResolution)
			if err == nil {
				files = append(files, f)
			}
		}
	}
	l.parsed[path] = files
	return files
}

// isStandard reports whether path is a standard-library package.
func (l *loaded) isStandard(path string) bool {
	if p := l.listed[path]; p != nil {
		return p.Standard
	}
	first, _, _ := strings.Cut(path, "/")
	return !strings.Contains(first, ".")
}

// typeDecl finds obj's declaration: its TypeSpec and the GenDecl holding it.
func (l *loaded) typeDecl(obj *types.TypeName) (*ast.TypeSpec, *ast.GenDecl) {
	if obj.Pkg() == nil {
		return nil, nil
	}
	for _, f := range l.filesOf(obj.Pkg().Path()) {
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, s := range gd.Specs {
				if ts := s.(*ast.TypeSpec); ts.Name.Name == obj.Name() {
					return ts, gd
				}
			}
		}
	}
	return nil, nil
}

// docGroups are the comment groups documenting a type: the spec's own, and
// the declaration's when it declares that type alone.
func docGroups(ts *ast.TypeSpec, gd *ast.GenDecl) []*ast.CommentGroup {
	var gs []*ast.CommentGroup
	if ts != nil && ts.Doc != nil {
		gs = append(gs, ts.Doc)
	}
	if gd != nil && gd.Doc != nil && !gd.Lparen.IsValid() {
		gs = append(gs, gd.Doc)
	}
	return gs
}

// typeDoc is obj's doc comment as text ("" when none), directives removed.
func (l *loaded) typeDoc(obj *types.TypeName) string {
	for _, g := range docGroups(l.typeDecl(obj)) {
		if t := g.Text(); t != "" {
			return t
		}
	}
	return ""
}

// typeDesc is what the page's file says about n: its doc comment, or what
// its JSONSchemaDescription method tells the model when there is none or
// //voqalize:nodoc keeps it for Go readers.
func (l *loaded) typeDesc(n *types.Named) string {
	if !l.hasDirective(n.Obj(), nodocDirective) {
		if doc := l.typeDoc(n.Obj()); doc != "" {
			return doc
		}
	}
	desc, _ := l.constantOf(nameMethod(n, "JSONSchemaDescription"))
	return desc
}

// hasDirective reports whether obj's doc comment holds the line directive.
func (l *loaded) hasDirective(obj *types.TypeName, directive string) bool {
	for _, g := range docGroups(l.typeDecl(obj)) {
		for _, c := range g.List {
			if strings.TrimRight(c.Text, " \t") == directive {
				return true
			}
		}
	}
	return false
}

// fieldDocs maps each field name of obj's struct declaration to its doc
// comment (or, failing that, its line comment).
func (l *loaded) fieldDocs(obj *types.TypeName) map[string]string {
	docs := map[string]string{}
	ts, _ := l.typeDecl(obj)
	if ts == nil {
		return docs
	}
	st, ok := ts.Type.(*ast.StructType)
	if !ok {
		return docs
	}
	for _, f := range st.Fields.List {
		text := ""
		if f.Doc != nil {
			text = f.Doc.Text()
		}
		if text == "" && f.Comment != nil {
			text = f.Comment.Text()
		}
		if len(f.Names) == 0 { // embedded: named by its type
			docs[embeddedName(f.Type)] = text
		}
		for _, n := range f.Names {
			docs[n.Name] = text
		}
	}
	return docs
}

func embeddedName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.StarExpr:
		return embeddedName(x.X)
	case *ast.SelectorExpr:
		return x.Sel.Name
	case *ast.Ident:
		return x.Name
	case *ast.IndexExpr:
		return embeddedName(x.X)
	case *ast.IndexListExpr:
		return embeddedName(x.X)
	}
	return ""
}

// ── Collecting ────────────────────────────────────────────────────────────────

// message is one action or event type and its wire name.
type message struct {
	named *types.Named
	wire  string
}

// candidate is a type found as an action or event, with where it sorts.
type candidate struct {
	named  *types.Named
	local  bool
	order  int // declaration index (local) or first-use index (other packages)
	action bool
	event  bool
}

// collect finds the package's actions and events (see the package doc).
func (l *loaded) collect() (actions, events []message, err error) {
	byType := map[*types.TypeName]*candidate{}
	declIndex := map[*types.TypeName]int{} // the package's types, in declaration order
	var list []*candidate
	get := func(n *types.Named) *candidate {
		obj := n.Origin().Obj()
		c := byType[obj]
		if c == nil {
			c = &candidate{named: n}
			if i, ok := declIndex[obj]; ok {
				c.local, c.order = true, i
			} else {
				c.order = len(list)
			}
			byType[obj] = c
			list = append(list, c)
		}
		return c
	}
	for _, f := range l.files {
		for _, d := range f.Decls {
			if gd, ok := d.(*ast.GenDecl); ok && gd.Tok == token.TYPE {
				for _, s := range gd.Specs {
					if obj, ok := l.info.Defs[s.(*ast.TypeSpec).Name].(*types.TypeName); ok {
						declIndex[obj] = len(declIndex)
					}
				}
			}
		}
	}

	// Declared types, in order: marked by a method or a directive.
	for _, f := range l.files {
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, s := range gd.Specs {
				ts := s.(*ast.TypeSpec)
				obj, _ := l.info.Defs[ts.Name].(*types.TypeName)
				if obj == nil || obj.IsAlias() || ts.TypeParams != nil {
					continue
				}
				n, ok := obj.Type().(*types.Named)
				if !ok || !isStruct(n) {
					continue
				}
				isAction := hasMethod(n, actionNameMethod) || l.hasDirective(obj, actionDirective)
				isEvent := hasMethod(n, eventNameMethod) || l.hasDirective(obj, eventDirective)
				if isAction || isEvent {
					c := get(n)
					c.action = c.action || isAction
					c.event = c.event || isEvent
				}
			}
		}
	}
	// Uses: Dispatch / ActionPayload / NewAppEvents arguments.
	var callErr error
	for _, f := range l.files {
		ast.Inspect(f, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || callErr != nil {
				return callErr == nil
			}
			fn := l.callee(call)
			if fn == nil || fn.Pkg() == nil || fn.Pkg().Path() != sdkPath {
				return true
			}
			var args []ast.Expr
			action := false
			switch fn.Name() {
			case "Dispatch":
				if recv := fn.Type().(*types.Signature).Recv(); recv == nil || !isSessionType(recv.Type()) {
					return true
				}
				args, action = call.Args, true
			case "ActionPayload":
				if fn.Type().(*types.Signature).Recv() != nil {
					return true
				}
				args, action = call.Args, true
			case "NewAppEvents":
				if fn.Type().(*types.Signature).Recv() != nil {
					return true
				}
				args = call.Args
			default:
				return true
			}
			if action && len(args) > 1 {
				args = args[:1]
			}
			for _, a := range args {
				n := l.structArg(a)
				if n == nil {
					continue
				}
				c := get(n)
				if action {
					c.action = true
				} else {
					c.event = true
				}
			}
			return true
		})
	}

	// Other packages' types first (Python lists what a module imports before
	// what it defines), each group in its order.
	slices.SortStableFunc(list, func(a, b *candidate) int {
		if a.local != b.local {
			if a.local {
				return 1
			}
			return -1
		}
		return a.order - b.order
	})
	for _, c := range list {
		name := c.named.Obj().Name()
		if c.action && c.event {
			return nil, nil, fmt.Errorf("%s is marked both an action and an event", name)
		}
		method := eventNameMethod
		if c.action {
			method = actionNameMethod
		}
		wire, err := l.wireName(c.named, method)
		if err != nil {
			return nil, nil, err
		}
		if c.action {
			actions = append(actions, message{named: c.named, wire: wire})
		} else {
			events = append(events, message{named: c.named, wire: wire})
		}
	}
	return actions, events, nil
}

func isStruct(n *types.Named) bool {
	_, ok := n.Underlying().(*types.Struct)
	return ok
}

func isSessionType(t types.Type) bool {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := t.(*types.Named)
	return ok && n.Obj().Name() == "Session" && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == sdkPath
}

// callee is the function or method a call calls, or nil.
func (l *loaded) callee(call *ast.CallExpr) *types.Func {
	fun := ast.Unparen(call.Fun)
	switch x := fun.(type) {
	case *ast.IndexExpr: // a generic function instantiated explicitly
		fun = x.X
	case *ast.IndexListExpr:
		fun = x.X
	}
	switch x := fun.(type) {
	case *ast.Ident:
		fn, _ := l.info.Uses[x].(*types.Func)
		return fn
	case *ast.SelectorExpr:
		if sel := l.info.Selections[x]; sel != nil {
			fn, _ := sel.Obj().(*types.Func)
			return fn
		}
		fn, _ := l.info.Uses[x.Sel].(*types.Func)
		return fn
	}
	return nil
}

// structArg is the named struct type of an argument's static type (through
// a pointer), or nil.
func (l *loaded) structArg(e ast.Expr) *types.Named {
	tv, ok := l.info.Types[e]
	if !ok || tv.Type == nil {
		return nil
	}
	t := types.Unalias(tv.Type)
	if p, ok := t.(*types.Pointer); ok {
		t = types.Unalias(p.Elem())
	}
	n, ok := t.(*types.Named)
	if !ok || !isStruct(n) {
		return nil
	}
	return n
}

// nameMethod returns n's (or *n's) method name with signature func() string.
func nameMethod(n *types.Named, name string) *types.Func {
	ms := types.NewMethodSet(types.NewPointer(n))
	sel := ms.Lookup(nil, name)
	if sel == nil {
		return nil
	}
	fn, ok := sel.Obj().(*types.Func)
	if !ok {
		return nil
	}
	sig := fn.Type().(*types.Signature)
	if sig.Params().Len() != 0 || sig.Results().Len() != 1 {
		return nil
	}
	if b, ok := sig.Results().At(0).Type().(*types.Basic); !ok || b.Kind() != types.String {
		return nil
	}
	return fn
}

func hasMethod(n *types.Named, name string) bool { return nameMethod(n, name) != nil }

// wireName is the constant method returns, or the type name in snake_case.
func (l *loaded) wireName(n *types.Named, method string) (string, error) {
	fn := nameMethod(n, method)
	if fn == nil {
		return snakeCase(n.Obj().Name()), nil
	}
	s, ok := l.constantOf(fn)
	if !ok {
		return "", fmt.Errorf("%s.%s must be `return <string constant>`, which the generator reads without running it", n.Obj().Name(), method)
	}
	return s, nil
}

// constantOf is the constant a func() string method returns; false when fn is
// nil or its body is anything but `return <string constant>`.
func (l *loaded) constantOf(fn *types.Func) (string, bool) {
	if fn == nil {
		return "", false
	}
	decl, file := l.funcDecl(fn)
	if decl == nil || decl.Body == nil || len(decl.Body.List) != 1 {
		return "", false
	}
	ret, ok := decl.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return "", false
	}
	expr := ret.Results[0]
	if fn.Pkg() == l.pkg {
		if tv, ok := l.info.Types[expr]; ok && tv.Value != nil && tv.Value.Kind() == constant.String {
			return constant.StringVal(tv.Value), true
		}
		return "", false
	}
	return l.constString(fn.Pkg(), file, expr)
}

// funcDecl finds a method's declaration and its file.
func (l *loaded) funcDecl(fn *types.Func) (*ast.FuncDecl, *ast.File) {
	recv := fn.Type().(*types.Signature).Recv()
	if recv == nil || fn.Pkg() == nil {
		return nil, nil
	}
	t := recv.Type()
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := t.(*types.Named)
	if !ok {
		return nil, nil
	}
	for _, f := range l.filesOf(fn.Pkg().Path()) {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Recv == nil || fd.Name.Name != fn.Name() || len(fd.Recv.List) != 1 {
				continue
			}
			if embeddedName(fd.Recv.List[0].Type) == n.Obj().Name() {
				return fd, f
			}
		}
	}
	return nil, nil
}

// constString evaluates, without type information, a string literal, a
// constant of pkg, or a constant of a package file imports.
func (l *loaded) constString(pkg *types.Package, file *ast.File, e ast.Expr) (string, bool) {
	e = ast.Unparen(e)
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind == token.STRING {
			s, err := strconv.Unquote(x.Value)
			return s, err == nil
		}
	case *ast.Ident:
		return lookupConst(pkg, x.Name)
	case *ast.SelectorExpr:
		id, ok := x.X.(*ast.Ident)
		if !ok {
			return "", false
		}
		for _, imp := range file.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			p := l.pkgs[path]
			if p == nil {
				continue
			}
			name := p.Name()
			if imp.Name != nil {
				name = imp.Name.Name
			}
			if name == id.Name {
				return lookupConst(p, x.Sel.Name)
			}
		}
	}
	return "", false
}

func lookupConst(pkg *types.Package, name string) (string, bool) {
	c, ok := pkg.Scope().Lookup(name).(*types.Const)
	if !ok || c.Val().Kind() != constant.String {
		return "", false
	}
	return constant.StringVal(c.Val()), true
}
