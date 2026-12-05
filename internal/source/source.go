// Package source finds the Go files a profile talks about and reads what the
// reports need from them: function extents and the lines where statements
// start. Nothing is executed; files are only parsed.
package source

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Module is a Go module on disk.
type Module struct {
	Path string // module path from go.mod, e.g. "example.com/mod"
	Root string // absolute directory holding go.mod
}

// FindModule walks up from dir to the nearest go.mod.
func FindModule(dir string) (Module, bool) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return Module{}, false
	}
	for {
		data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil {
			if p := ModulePath(data); p != "" {
				return Module{Path: p, Root: dir}, true
			}
			return Module{}, false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return Module{}, false
		}
		dir = parent
	}
}

// ModulePath returns the module path declared in go.mod data, or "".
// It handles comments, quoted paths and the parenthesized form.
func ModulePath(data []byte) string {
	for len(data) > 0 {
		var line []byte
		line, data, _ = bytes.Cut(data, []byte("\n"))
		if i := bytes.Index(line, []byte("//")); i >= 0 {
			line = line[:i]
		}
		f := strings.Fields(string(line))
		if len(f) == 0 || f[0] != "module" {
			continue
		}
		var p string
		switch {
		case len(f) >= 2 && f[1] != "(":
			p = f[1]
		default: // module ( path )
			for len(data) > 0 {
				line, data, _ = bytes.Cut(data, []byte("\n"))
				if g := strings.Fields(string(line)); len(g) > 0 && g[0] != ")" {
					p = g[0]
					break
				}
			}
		}
		if u, err := strconv.Unquote(p); err == nil {
			p = u
		}
		return p
	}
	return ""
}

// Resolver maps the file names of a profile to display paths and to files on
// disk.
type Resolver struct {
	Module Module // Path may be set without Root (-module flag)
}

// Display is the name shown in reports: the profile name without the module
// prefix ("pkg/a.go"), unchanged when it is outside the module.
func (r Resolver) Display(name string) string {
	name = filepath.ToSlash(name)
	if r.Module.Path != "" {
		if rest, ok := strings.CutPrefix(name, r.Module.Path+"/"); ok {
			return rest
		}
	}
	return name
}

// Package is the display name of the package holding a file; "." is the
// module root package.
func (r Resolver) Package(name string) string {
	return path.Dir(r.Display(name))
}

// Path returns the file on disk for a profile name, if it can be found.
func (r Resolver) Path(name string) (string, bool) {
	var p string
	switch {
	case filepath.IsAbs(name):
		p = name
	case r.Module.Root != "" && r.Module.Path != "" && strings.HasPrefix(filepath.ToSlash(name), r.Module.Path+"/"):
		rel := strings.TrimPrefix(filepath.ToSlash(name), r.Module.Path+"/")
		p = filepath.Join(r.Module.Root, filepath.FromSlash(rel))
	default:
		return "", false
	}
	if st, err := os.Stat(p); err != nil || st.IsDir() {
		return "", false
	}
	return p, true
}

// Pos is a position in a file, 1-based.
type Pos struct{ Line, Col int }

// Less orders positions.
func (p Pos) Less(o Pos) bool { return p.Line < o.Line || p.Line == o.Line && p.Col < o.Col }

// Func is a function or method declaration.
type Func struct {
	Name       string // "Name", "T.Method" or "(*T).Method"
	Start, End Pos    // End is just past the closing brace
}

// File is what the reports need from one source file.
type File struct {
	Funcs []Func // in source order
	Stmts []Pos  // start of every statement in a statement list, sorted
	// Generated reports a "// Code generated ... DO NOT EDIT." header.
	Generated bool
}

// Analyze parses a Go file.
func Analyze(filename string) (*File, error) {
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, filename, nil, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	pos := func(p token.Pos) Pos {
		x := fset.Position(p)
		return Pos{x.Line, x.Column}
	}
	out := &File{Generated: ast.IsGenerated(af)}
	for _, d := range af.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		out.Funcs = append(out.Funcs, Func{Name: funcName(fd), Start: pos(fd.Pos()), End: pos(fd.End())})
	}
	// Statements as the cover tool counts them: the members of statement
	// lists (block bodies, case and select clauses), at any depth.
	addList := func(list []ast.Stmt) {
		for _, s := range list {
			for {
				if l, ok := s.(*ast.LabeledStmt); ok {
					s = l.Stmt
					continue
				}
				break
			}
			if _, empty := s.(*ast.EmptyStmt); empty {
				continue
			}
			out.Stmts = append(out.Stmts, pos(s.Pos()))
		}
	}
	ast.Inspect(af, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BlockStmt:
			addList(n.List)
		case *ast.CaseClause:
			addList(n.Body)
		case *ast.CommClause:
			addList(n.Body)
		}
		return true
	})
	slices.SortFunc(out.Stmts, func(a, b Pos) int {
		switch {
		case a.Less(b):
			return -1
		case b.Less(a):
			return 1
		}
		return 0
	})
	out.Stmts = slices.Compact(out.Stmts)
	return out, nil
}

func funcName(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return fd.Name.Name
	}
	return recvName(fd.Recv.List[0].Type) + "." + fd.Name.Name
}

func recvName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.StarExpr:
		return "(*" + recvName(t.X) + ")"
	case *ast.IndexExpr: // generic receiver T[K]
		return recvName(t.X)
	case *ast.IndexListExpr:
		return recvName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.ParenExpr:
		return recvName(t.X)
	}
	return "?"
}
