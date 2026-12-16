package lint

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"

	"github.com/aethiopicuschan/purego-lint/internal/golist"
)

// typeChecker type-checks packages from source. Unlike the go command, it goes
// on after errors, both within a package and in the packages importing it.
type typeChecker struct {
	fset *token.FileSet
	pkgs map[string]*golist.Package
	// report is called with the errors of the packages for which full returns
	// true. The function bodies of all other packages are skipped.
	report func(p *golist.Package, pos token.Position, message string)
	full   func(p *golist.Package) bool
	sizes  types.Sizes
	done   map[string]*types.Package
}

var errUnavailable = errors.New("package is not available")

// check returns the possibly incomplete package with the given import path.
func (c *typeChecker) check(path string) (*types.Package, error) {
	if path == "unsafe" {
		return types.Unsafe, nil
	}
	if pkg, ok := c.done[path]; ok {
		if pkg == nil {
			return nil, errUnavailable
		}
		return pkg, nil
	}
	c.done[path] = nil // also ends import cycles
	p := c.pkgs[path]
	if p == nil || len(p.GoFiles) == 0 {
		return nil, errUnavailable
	}
	var files []*ast.File
	for _, name := range join(p.Dir, p.GoFiles) {
		// Syntax errors are reported by go list.
		if f, _ := parser.ParseFile(c.fset, name, nil, parser.SkipObjectResolution); f != nil {
			files = append(files, f)
		}
	}
	full := c.full(p)
	conf := types.Config{
		IgnoreFuncBodies: !full,
		Sizes:            c.sizes,
		Importer: importerFunc(func(path string) (*types.Package, error) {
			if mapped, ok := p.ImportMap[path]; ok {
				path = mapped
			}
			return c.check(path)
		}),
		Error: func(err error) {
			var terr types.Error
			if full && errors.As(err, &terr) {
				c.report(p, c.fset.PositionFor(terr.Pos, false), terr.Msg)
			}
		},
	}
	pkg, _ := conf.Check(path, c.fset, files, nil)
	if pkg == nil {
		return nil, fmt.Errorf("type-checking %s failed", path)
	}
	// Importers only see a package as usable if it is complete.
	pkg.MarkComplete()
	c.done[path] = pkg
	return pkg, nil
}

type importerFunc func(string) (*types.Package, error)

func (f importerFunc) Import(path string) (*types.Package, error) { return f(path) }
