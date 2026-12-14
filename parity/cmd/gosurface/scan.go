package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

// platformOnly is the directive that lets a file no listed platform
// compiles export API: "//parity:platform-only <reason>".
const platformOnly = "//parity:platform-only"

// nestedModuleOK is the one directory below the module root that may hold
// its own go.mod: the parity bench.
const nestedModuleOK = "parity"

// scanTree checks the module tree in dir for API the per-platform listing
// cannot see:
//   - every non-test .go file of every package (internal packages and
//     package main aside) is read regardless of build constraints; one that
//     no listed platform compiles (CGO_ENABLED=0, so cgo files; custom build
//     tags; other GOOS/GOARCH) may not declare exported top-level names
//     (constants, variables, types, functions, methods of exported types),
//     unless it says "//parity:platform-only <reason>";
//   - a directory whose name starts with "_" or "." (Go ignores it) may not
//     hold .go files, at any depth;
//   - no directory but parity/ may hold its own go.mod (a nested module is
//     not part of this module, so its API would be listed nowhere).
//
// testdata directories are skipped. All problems are returned together.
func scanTree(dir string) error {
	var problems, pkgDirs []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		if path == dir {
			pkgDirs = append(pkgDirs, path)
			return nil
		}
		rel := relSlash(dir, path)
		name := d.Name()
		switch {
		case name == "testdata" || name == ".git":
			return filepath.SkipDir
		case strings.HasPrefix(name, "_") || strings.HasPrefix(name, "."):
			first, err := firstGoFile(path)
			if err != nil {
				return err
			}
			if first != "" {
				problems = append(problems, fmt.Sprintf("%s/: Go ignores a directory whose name starts with %q, but it holds .go files (%s); move them into a package or delete them",
					rel, name[:1], relSlash(dir, first)))
			}
			return filepath.SkipDir
		case fileExists(filepath.Join(path, "go.mod")):
			if rel != nestedModuleOK {
				problems = append(problems, fmt.Sprintf("%s/go.mod: a nested module is not part of this module and its API would be listed nowhere; only %s/ may have one",
					rel, nestedModuleOK))
			}
			return filepath.SkipDir
		}
		pkgDirs = append(pkgDirs, path)
		return nil
	})
	if err != nil {
		return err
	}
	for _, p := range pkgDirs {
		ps, err := scanPackageDir(dir, p)
		if err != nil {
			return err
		}
		problems = append(problems, ps...)
	}
	if len(problems) > 0 {
		slices.Sort(problems)
		return fmt.Errorf("API the listing cannot see:\n  %s", strings.Join(problems, "\n  "))
	}
	return nil
}

// scanPackageDir reports the exported declarations in files of one
// directory that no listed platform compiles.
func scanPackageDir(root, dir string) ([]string, error) {
	rel := relSlash(root, dir)
	if slices.Contains(strings.Split(rel, "/"), "internal") {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, e := range entries {
		n := e.Name()
		if e.Type().IsRegular() && strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
			files = append(files, n)
		}
	}
	if len(files) == 0 {
		return nil, nil
	}
	compiled := map[string]bool{}
	for _, p := range Platforms {
		goos, goarch, _ := strings.Cut(p, "/")
		ctx := build.Default
		ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled = goos, goarch, false
		pkg, err := ctx.ImportDir(dir, 0)
		var noGo *build.NoGoError
		switch {
		case errors.As(err, &noGo):
			continue
		case err != nil && pkg == nil:
			return nil, fmt.Errorf("%s: %w", rel, err)
		}
		for _, f := range pkg.GoFiles {
			compiled[f] = true
		}
	}

	var problems []string
	fset := token.NewFileSet()
	for _, n := range files {
		if compiled[n] {
			continue
		}
		path := filepath.Join(dir, n)
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		if f.Name.Name == "main" {
			continue
		}
		names := exportedDecls(f)
		if len(names) == 0 {
			continue
		}
		file := relSlash(root, path)
		reason, marked := platformOnlyReason(f)
		switch {
		case !marked:
			problems = append(problems, fmt.Sprintf("%s: no listed platform (%s; CGO_ENABLED=0) compiles this file (cgo, build tags or GOOS/GOARCH), but it exports %s; build it on a listed platform, or add %s <reason>",
				file, strings.Join(Platforms, ", "), strings.Join(names, ", "), platformOnly))
		case !reasonOK(reason):
			problems = append(problems, fmt.Sprintf("%s: %s needs a reason (%s)", file, platformOnly, reasonRule))
		}
	}
	return problems, nil
}

// exportedDecls lists the exported top-level names a file declares: its
// constants, variables, types and functions, and the exported methods of
// its exported types (as Type.Method).
func exportedDecls(f *ast.File) []string {
	var names []string
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if !d.Name.IsExported() {
				continue
			}
			if d.Recv == nil {
				names = append(names, d.Name.Name)
			} else if t := recvTypeName(d.Recv.List[0].Type); ast.IsExported(t) {
				names = append(names, t+"."+d.Name.Name)
			}
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					if s.Name.IsExported() {
						names = append(names, s.Name.Name)
					}
				case *ast.ValueSpec:
					for _, n := range s.Names {
						if n.IsExported() {
							names = append(names, n.Name)
						}
					}
				}
			}
		}
	}
	return names
}

// recvTypeName is the base type name of a method receiver (T, *T, T[K]).
func recvTypeName(e ast.Expr) string {
	for {
		switch t := e.(type) {
		case *ast.StarExpr:
			e = t.X
		case *ast.ParenExpr:
			e = t.X
		case *ast.IndexExpr:
			e = t.X
		case *ast.IndexListExpr:
			e = t.X
		case *ast.Ident:
			return t.Name
		default:
			return ""
		}
	}
}

// platformOnlyReason finds the file's //parity:platform-only directive.
func platformOnlyReason(f *ast.File) (reason string, ok bool) {
	for _, g := range f.Comments {
		for _, c := range g.List {
			if rest, found := strings.CutPrefix(c.Text, platformOnly); found && (rest == "" || rest[0] == ' ' || rest[0] == '\t') {
				return strings.TrimSpace(rest), true
			}
		}
	}
	return "", false
}

// reasonRule says what reasonOK requires (the same rule as parity/cmd/report).
const reasonRule = "at least 8 characters that are not whitespace or invisible format characters"

// reasonOK reports whether s has at least 8 characters that are neither
// Unicode whitespace nor format characters (category Cf, such as U+200B).
func reasonOK(s string) bool {
	n := 0
	for _, r := range s {
		if !unicode.IsSpace(r) && !unicode.Is(unicode.Cf, r) {
			n++
		}
	}
	return n >= 8
}

// firstGoFile returns the first .go file at or below dir, or "".
func firstGoFile(dir string) (string, error) {
	var first string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".go") {
			first = path
			return fs.SkipAll
		}
		return nil
	})
	return first, err
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func relSlash(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}
