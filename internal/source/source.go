// Package source classifies files and extracts imports from Go files.
package source

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
)

// Kind is the role a file plays in a Go package.
type Kind int

const (
	Other Kind = iota
	Go
	C
	Header
	Assembly
	Object
)

// Classify determines the kind of a file from its name, following go/build.
func Classify(name string) Kind {
	switch filepath.Ext(name) {
	case ".go":
		return Go
	case ".c", ".cc", ".cpp", ".cxx", ".m", ".f", ".F", ".for", ".f90", ".swig", ".swigcxx":
		return C
	case ".h", ".hh", ".hpp", ".hxx":
		return Header
	case ".s", ".S", ".sx":
		return Assembly
	case ".syso":
		return Object
	}
	return Other
}

// Import is an import declaration.
type Import struct {
	Path string
	Pos  token.Position
}

// Imports returns the imports of a Go file. On a syntax error it returns the
// imports that could be read along with the error.
func Imports(path string) ([]Import, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
	if f == nil {
		return nil, err
	}
	var imports []Import
	for _, spec := range f.Imports {
		p, uerr := strconv.Unquote(spec.Path.Value)
		if uerr != nil {
			continue // the parser has already reported it
		}
		// Ignore //line directives: they could point at another file.
		imports = append(imports, Import{Path: p, Pos: fset.PositionFor(spec.Pos(), false)})
	}
	return imports, err
}

// Declared returns the names a Go file adds to its package: top-level
// declarations, methods, and the fields and methods inside type declarations.
func Declared(path string) []string {
	f, _ := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if f == nil {
		return nil
	}
	var names []string
	add := func(ids ...*ast.Ident) {
		for _, id := range ids {
			names = append(names, id.Name)
		}
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			add(d.Name)
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch spec := spec.(type) {
				case *ast.ValueSpec:
					add(spec.Names...)
				case *ast.TypeSpec:
					add(spec.Name)
					ast.Inspect(spec.Type, func(n ast.Node) bool {
						if field, ok := n.(*ast.Field); ok {
							add(field.Names...)
						}
						return true
					})
				}
			}
		}
	}
	return names
}
