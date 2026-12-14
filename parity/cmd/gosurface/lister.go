package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/constant"
	"go/types"
	"os"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
)

// Surface is the parity bench's Surface JSON (parity/CONTRACT.md).
type Surface struct {
	Language string `json:"language"`
	Source   string `json:"source"`
	Items    []Item `json:"items"`
}

// Item is one exported name.
type Item struct {
	ID        string  `json:"id"`
	Kind      string  `json:"kind"`
	Parent    *string `json:"parent"`
	Signature string  `json:"signature"`
	Value     string  `json:"value,omitempty"`
}

// JSON renders the surface deterministically: 2-space indent, no HTML
// escaping (signatures hold "<-chan" and "&"), trailing newline.
func (s *Surface) JSON() ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(s); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// List loads the module in dir and returns its exported API.
//
// Rules:
//   - Packages: every package of the module except those with an "internal"
//     path element and commands (package main). Each is an item of kind
//     "module" whose id is rootName for the root package and
//     rootName/<path below the module> for the others.
//   - Package members (parent = the package id): constants ("constant",
//     value = Go literal text), variables ("attribute", or "exception" when
//     the variable's type implements error), functions ("function"), and
//     types: "interface", "struct", "exception" (a non-interface type that
//     implements error with a value or pointer receiver), or "type" for any
//     other defined type and for aliases.
//   - Type members (parent = the type id): exported struct fields
//     ("field"), methods declared on the type with a value or pointer
//     receiver ("method", signature prefixed "(T) " or "(*T) " for the
//     receiver the method needs), interface methods ("method"), and embedded
//     types ("field", signature "embedded <type>").
//   - Promoted members are listed once, at the type that declares them. The
//     exception is a member promoted from a type that is not itself listed
//     (an unexported type of the module, or a type of an internal package):
//     there it is listed at the first listed type that embeds it, since it
//     is part of that type's API and would otherwise appear nowhere. An
//     alias of such a type lists the members of its target.
//   - Types in signatures are written as in Go source, with packages of this
//     module named by their id and other packages by import path.
//   - A listed item whose type refers to a type of this module that is not
//     listed (unexported, or in an internal package) is an error: callers
//     could not name that type and go.json would not describe it. Embedding
//     such a type, or an exported alias of it, is fine (its members are
//     listed where it is embedded or aliased).
//   - The module is listed once per platform in Platforms; the lists must be
//     identical, so API behind a build constraint cannot hide.
//   - Before listing, scanTree reads every file regardless of build
//     constraints and checks the directory layout (see scan.go), so API in a
//     file no listed platform compiles, in an ignored directory or in a
//     nested module cannot hide either.
//   - The command line, cmd/voqalize, is read statically by listCLI (see
//     cli.go): its commands (kind cli_command) and flags (cli_flag).
func List(dir, rootName, version string) (*Surface, error) {
	if err := scanTree(dir); err != nil {
		return nil, err
	}
	var first *Surface
	for i, p := range Platforms {
		s, err := listPlatform(dir, rootName, version, p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		if i == 0 {
			first = s
			continue
		}
		if d := diffItems(first.Items, s.Items); d != "" {
			return nil, fmt.Errorf("exported API differs between %s and %s (build constraints?):\n%s", Platforms[0], p, d)
		}
	}
	cli, err := listCLI(dir)
	if err != nil {
		return nil, err
	}
	first.Items = append(first.Items, cli...)
	slices.SortFunc(first.Items, func(a, b Item) int { return strings.Compare(a.ID, b.ID) })
	return first, nil
}

// Platforms are the GOOS/GOARCH pairs the module is listed for.
var Platforms = []string{"linux/amd64", "darwin/arm64", "windows/amd64"}

// diffItems describes how b differs from a, "" when equal.
func diffItems(a, b []Item) string {
	key := func(it Item) string {
		parent := ""
		if it.Parent != nil {
			parent = *it.Parent
		}
		return fmt.Sprintf("%s kind=%s parent=%s signature=%q value=%q", it.ID, it.Kind, parent, it.Signature, it.Value)
	}
	inA := map[string]bool{}
	for _, it := range a {
		inA[key(it)] = true
	}
	inB := map[string]bool{}
	for _, it := range b {
		inB[key(it)] = true
	}
	var lines []string
	for _, it := range a {
		if k := key(it); !inB[k] {
			lines = append(lines, "  only on the first: "+k)
		}
	}
	for _, it := range b {
		if k := key(it); !inA[k] {
			lines = append(lines, "  only on the second: "+k)
		}
	}
	return strings.Join(lines, "\n")
}

func listPlatform(dir, rootName, version, platform string) (*Surface, error) {
	goos, goarch, _ := strings.Cut(platform, "/")
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedTypes | packages.NeedModule,
		Dir:  dir,
		Env:  append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0"),
	}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil {
		return nil, err
	}
	var errs []string
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		for _, e := range p.Errors {
			errs = append(errs, e.Error())
		}
	})
	if len(errs) > 0 {
		return nil, fmt.Errorf("loading %s:\n%s", dir, strings.Join(errs, "\n"))
	}
	if len(pkgs) == 0 || pkgs[0].Module == nil {
		return nil, fmt.Errorf("no module found in %s", dir)
	}

	l := &lister{
		modPath:  pkgs[0].Module.Path,
		rootName: rootName,
		listed:   map[string]bool{},
		ids:      map[string]bool{},
	}
	var keep []*packages.Package
	for _, p := range pkgs {
		if p.Name == "main" || l.isInternal(p.PkgPath) {
			continue
		}
		l.listed[p.PkgPath] = true
		keep = append(keep, p)
	}
	for _, p := range keep {
		l.pkg(p.Types)
	}
	if l.err != nil {
		return nil, l.err
	}
	if len(l.leaks) > 0 {
		slices.Sort(l.leaks)
		return nil, fmt.Errorf("exported API refers to types of this module that are not listed (unexported or internal); export them, or use an exported alias:\n  %s",
			strings.Join(slices.Compact(l.leaks), "\n  "))
	}
	slices.SortFunc(l.items, func(a, b Item) int { return strings.Compare(a.ID, b.ID) })
	if l.items == nil {
		l.items = []Item{}
	}
	return &Surface{
		Language: "go",
		Source:   l.modPath + "@" + version,
		Items:    l.items,
	}, nil
}

var errorIface = types.Universe.Lookup("error").Type().Underlying().(*types.Interface)

type lister struct {
	modPath  string
	rootName string
	listed   map[string]bool // import paths of listed packages
	items    []Item
	ids      map[string]bool
	cur      *types.Package
	err      error
	leaks    []string // "<item id>: <type>" for each unlisted type an item refers to
}

func (l *lister) add(id, kind, parent, sig, value string) {
	if l.ids[id] {
		if l.err == nil {
			l.err = fmt.Errorf("duplicate id %s", id)
		}
		return
	}
	l.ids[id] = true
	it := Item{ID: id, Kind: kind, Signature: sig, Value: value}
	if parent != "" {
		it.Parent = &parent
	}
	l.items = append(l.items, it)
}

func (l *lister) owned(path string) bool {
	return path == l.modPath || strings.HasPrefix(path, l.modPath+"/")
}

func (l *lister) isInternal(path string) bool {
	rel := strings.TrimPrefix(strings.TrimPrefix(path, l.modPath), "/")
	return slices.Contains(strings.Split(rel, "/"), "internal")
}

// pkgID is the id prefix for a package of the module.
func (l *lister) pkgID(path string) string {
	return l.rootName + strings.TrimPrefix(path, l.modPath)
}

// qualify names packages in type strings.
func (l *lister) qualify(p *types.Package) string {
	if p == l.cur {
		return ""
	}
	if l.owned(p.Path()) {
		return l.pkgID(p.Path())
	}
	return p.Path()
}

func (l *lister) str(t types.Type) string { return types.TypeString(t, l.qualify) }

// unlisted reports whether a named type belongs to this module but is not
// listed itself, so members it promotes are listed where it is embedded.
func (l *lister) unlisted(obj *types.TypeName) bool {
	if obj.Pkg() == nil || !l.owned(obj.Pkg().Path()) {
		return false
	}
	return !obj.Exported() || !l.listed[obj.Pkg().Path()]
}

func (l *lister) pkg(p *types.Package) {
	l.cur = p
	pid := l.pkgID(p.Path())
	l.add(pid, "module", "", "", "")
	scope := p.Scope()
	for _, name := range scope.Names() { // sorted
		obj := scope.Lookup(name)
		if !obj.Exported() {
			continue
		}
		id := pid + "." + name
		switch o := obj.(type) {
		case *types.Const:
			l.add(id, "constant", pid, l.str(o.Type()), constValue(o.Val()))
			l.check(id, o.Type())
		case *types.Var:
			kind := "attribute"
			if types.Implements(o.Type(), errorIface) {
				kind = "exception"
			}
			l.add(id, kind, pid, l.str(o.Type()), "")
			l.check(id, o.Type())
		case *types.Func:
			l.add(id, "function", pid, l.str(o.Type()), "")
			l.check(id, o.Type())
		case *types.TypeName:
			l.typeName(id, pid, o)
		}
	}
}

func (l *lister) typeName(id, pid string, obj *types.TypeName) {
	if alias, ok := obj.Type().(*types.Alias); ok {
		l.add(id, "type", pid, tparams(alias.TypeParams(), l)+"= "+l.str(alias.Rhs()), "")
		l.checkTParams(id, alias.TypeParams())
		// An alias of a type that is listed nowhere else carries its members.
		if n, ok := types.Unalias(alias).(*types.Named); ok && l.unlisted(n.Obj()) {
			l.members(id, obj.Name(), n)
			for i := range n.TypeArgs().Len() {
				l.check(id, n.TypeArgs().At(i))
			}
		} else {
			l.check(id, alias.Rhs())
		}
		return
	}
	named, ok := obj.Type().(*types.Named)
	if !ok {
		return
	}
	tp := tparams(named.TypeParams(), l)
	var kind, sig string
	switch u := named.Underlying().(type) {
	case *types.Interface:
		kind, sig = "interface", tp+"interface"
		if !u.IsMethodSet() { // a constraint: its type set is the signature
			sig = tp + l.str(u)
		}
	case *types.Struct:
		kind, sig = "struct", tp+"struct"
	default:
		kind, sig = "type", tp+l.str(u)
	}
	if kind != "interface" && named.TypeParams().Len() == 0 &&
		(types.Implements(named, errorIface) || types.Implements(types.NewPointer(named), errorIface)) {
		kind = "exception"
	}
	l.add(id, kind, pid, sig, "")
	l.checkTParams(id, named.TypeParams())
	switch u := named.Underlying().(type) {
	case *types.Struct: // fields are checked one by one
	case *types.Interface:
		if !u.IsMethodSet() {
			l.check(id, u) // a constraint's type set
		} // methods are checked one by one
	default:
		l.check(id, u)
	}
	l.members(id, obj.Name(), named)
}

// members lists a type's members; recv is the receiver name methods show.
func (l *lister) members(id, recv string, named *types.Named) {
	switch u := named.Underlying().(type) {
	case *types.Interface:
		l.ifaceMembers(id, u, map[string]bool{})
	case *types.Struct:
		l.structFields(id, named, u)
		l.methods(id, recv, named)
	default:
		l.methods(id, recv, named)
	}
}

// structFields lists exported fields, descending into embedded types that
// are not listed themselves.
func (l *lister) structFields(id string, outer *types.Named, s *types.Struct) {
	for i := range s.NumFields() {
		f := s.Field(i)
		if f.Embedded() {
			if n := namedOf(f.Type()); n != nil && l.unlisted(n.Obj()) {
				if inner, ok := n.Underlying().(*types.Struct); ok {
					l.promotedFields(id, outer, inner)
				}
				continue
			}
			if f.Exported() {
				l.add(id+"."+f.Name(), "field", id, "embedded "+l.str(f.Type()), "")
				l.check(id+"."+f.Name(), f.Type())
			}
			continue
		}
		if f.Exported() {
			l.add(id+"."+f.Name(), "field", id, l.str(f.Type()), "")
			l.check(id+"."+f.Name(), f.Type())
		}
	}
}

// promotedFields lists the fields of an unlisted embedded struct that are
// actually promoted to outer (not shadowed, not ambiguous).
func (l *lister) promotedFields(id string, outer *types.Named, s *types.Struct) {
	for i := range s.NumFields() {
		f := s.Field(i)
		if f.Embedded() {
			if n := namedOf(f.Type()); n != nil && l.unlisted(n.Obj()) {
				if inner, ok := n.Underlying().(*types.Struct); ok {
					l.promotedFields(id, outer, inner)
				}
				continue
			}
		}
		if !f.Exported() {
			continue
		}
		obj, _, _ := types.LookupFieldOrMethod(outer, true, f.Pkg(), f.Name())
		if obj != f {
			continue
		}
		sig := l.str(f.Type())
		if f.Embedded() {
			sig = "embedded " + sig
		}
		l.add(id+"."+f.Name(), "field", id, sig, "")
		l.check(id+"."+f.Name(), f.Type())
	}
}

// methods lists the exported methods of named: those it declares, and those
// promoted to it only through unlisted embedded types.
func (l *lister) methods(id, recv string, named *types.Named) {
	ptrSet := types.NewMethodSet(types.NewPointer(named))
	valSet := types.NewMethodSet(named)
	for sel := range ptrSet.Methods() {
		m := sel.Obj().(*types.Func)
		if !m.Exported() {
			continue
		}
		if len(sel.Index()) > 1 && !l.promotedThroughUnlisted(named, sel.Index()) {
			continue
		}
		r := "(*" + recv + ") "
		if valSet.Lookup(m.Pkg(), m.Name()) != nil {
			r = "(" + recv + ") "
		}
		l.add(id+"."+m.Name(), "method", id, r+l.str(m.Type()), "")
		l.check(id+"."+m.Name(), m.Type())
	}
}

// promotedThroughUnlisted reports whether every embedded field on the path
// to a promoted method has a type that is not listed itself.
func (l *lister) promotedThroughUnlisted(named *types.Named, index []int) bool {
	var t types.Type = named
	for _, i := range index[:len(index)-1] {
		s, ok := t.Underlying().(*types.Struct)
		if !ok {
			return false
		}
		n := namedOf(s.Field(i).Type())
		if n == nil || !l.unlisted(n.Obj()) {
			return false
		}
		t = n
	}
	return true
}

// ifaceMembers lists an interface's own methods and embedded types,
// descending into embedded interfaces that are not listed themselves.
func (l *lister) ifaceMembers(id string, iface *types.Interface, seen map[string]bool) {
	for i := range iface.NumExplicitMethods() {
		m := iface.ExplicitMethod(i)
		if m.Exported() && !seen[m.Name()] {
			seen[m.Name()] = true
			l.add(id+"."+m.Name(), "method", id, l.str(m.Type()), "")
			l.check(id+"."+m.Name(), m.Type())
		}
	}
	for i := range iface.NumEmbeddeds() {
		et := iface.EmbeddedType(i)
		n := namedOf(et)
		if n == nil {
			continue // a type-set term such as ~int; it is in the type's signature
		}
		if l.unlisted(n.Obj()) {
			if inner, ok := n.Underlying().(*types.Interface); ok {
				l.ifaceMembers(id, inner, seen)
			}
			continue
		}
		name := n.Obj().Name()
		if !seen["embedded:"+name] {
			seen["embedded:"+name] = true
			l.add(id+"."+name, "field", id, "embedded "+l.str(et), "")
		}
	}
}

// check records every type of this module that t refers to and that is not
// listed, as a leak of item id. Embedded unlisted types are looked through.
func (l *lister) check(id string, t types.Type) {
	l.walk(id, t, map[types.Type]bool{})
}

func (l *lister) checkTParams(id string, list *types.TypeParamList) {
	for i := range list.Len() {
		l.check(id, list.At(i).Constraint())
	}
}

func (l *lister) leak(id string, obj *types.TypeName) {
	l.leaks = append(l.leaks, fmt.Sprintf("%s: refers to %s.%s", id, l.pkgID(obj.Pkg().Path()), obj.Name()))
}

func (l *lister) walk(id string, t types.Type, seen map[types.Type]bool) {
	if t == nil || seen[t] {
		return
	}
	seen[t] = true
	switch t := t.(type) {
	case *types.Basic, *types.TypeParam:
	case *types.Alias:
		if l.unlisted(t.Obj()) {
			l.leak(id, t.Obj())
		}
		for i := range t.TypeArgs().Len() {
			l.walk(id, t.TypeArgs().At(i), seen)
		}
	case *types.Named:
		if l.unlisted(t.Obj()) {
			l.leak(id, t.Obj())
		}
		for i := range t.TypeArgs().Len() {
			l.walk(id, t.TypeArgs().At(i), seen)
		}
	case *types.Pointer:
		l.walk(id, t.Elem(), seen)
	case *types.Slice:
		l.walk(id, t.Elem(), seen)
	case *types.Array:
		l.walk(id, t.Elem(), seen)
	case *types.Chan:
		l.walk(id, t.Elem(), seen)
	case *types.Map:
		l.walk(id, t.Key(), seen)
		l.walk(id, t.Elem(), seen)
	case *types.Tuple:
		for v := range t.Variables() {
			l.walk(id, v.Type(), seen)
		}
	case *types.Signature:
		for i := range t.TypeParams().Len() {
			l.walk(id, t.TypeParams().At(i).Constraint(), seen)
		}
		l.walk(id, t.Params(), seen)
		l.walk(id, t.Results(), seen)
	case *types.Struct: // a struct literal in a signature
		for f := range t.Fields() {
			if n := namedOf(f.Type()); f.Embedded() && n != nil && l.unlisted(n.Obj()) {
				l.walk(id, n.Underlying(), seen)
				continue
			}
			if f.Exported() {
				l.walk(id, f.Type(), seen)
			}
		}
	case *types.Interface:
		for m := range t.ExplicitMethods() {
			if m.Exported() {
				l.walk(id, m.Type(), seen)
			}
		}
		for et := range t.EmbeddedTypes() {
			if n := namedOf(et); n != nil && l.unlisted(n.Obj()) {
				l.walk(id, n.Underlying(), seen)
				continue
			}
			l.walk(id, et, seen)
		}
	case *types.Union:
		for i := range t.Len() {
			l.walk(id, t.Term(i).Type(), seen)
		}
	}
}

// namedOf returns the named type of t or *t, looking through aliases.
func namedOf(t types.Type) *types.Named {
	t = types.Unalias(t)
	if p, ok := t.(*types.Pointer); ok {
		t = types.Unalias(p.Elem())
	}
	n, _ := t.(*types.Named)
	return n
}

func tparams(list *types.TypeParamList, l *lister) string {
	if list.Len() == 0 {
		return ""
	}
	parts := make([]string, list.Len())
	for i := range list.Len() {
		tp := list.At(i)
		parts[i] = tp.Obj().Name() + " " + l.str(tp.Constraint())
	}
	return "[" + strings.Join(parts, ", ") + "] "
}

// constValue writes a constant's value as Go literal text.
func constValue(v constant.Value) string {
	switch v.Kind() {
	case constant.String:
		return strconv.Quote(constant.StringVal(v))
	case constant.Float:
		// The nearest float64, shortest form: what Python's repr shows.
		f, _ := constant.Float64Val(v)
		return strconv.FormatFloat(f, 'g', -1, 64)
	default: // Bool, Int, Complex
		return v.ExactString()
	}
}
