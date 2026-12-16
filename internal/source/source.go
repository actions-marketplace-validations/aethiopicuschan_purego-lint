// Package source classifies files and extracts imports from Go files.
package source

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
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
	// Ignore is the ignore comment that applies to the import, if any.
	Ignore *Ignore
}

// IgnoreNextLine is the comment that suppresses violations on the next line of
// code. Blank lines and comments in between are skipped, because a comment
// directly above import "C" would become part of the C code.
const IgnoreNextLine = "ignore-purego-lint-next-line"

// Ignore is a parsed ignore comment.
type Ignore struct {
	// Rules lists the rules to ignore. It is empty if all rules are.
	Rules []string
}

// Matches reports whether the comment suppresses a rule.
func (i *Ignore) Matches(rule string) bool {
	return i != nil && (len(i.Rules) == 0 || slices.Contains(i.Rules, rule))
}

// parseIgnore parses a comment of the form
//
//	// ignore-purego-lint-next-line [rule, ...] [-- reason]
//
// and returns nil for other comments.
func parseIgnore(comment string) *Ignore {
	text := strings.TrimPrefix(comment, "//")
	if block, ok := strings.CutPrefix(comment, "/*"); ok {
		text = strings.TrimSuffix(block, "*/")
	}
	fields := strings.FieldsFunc(text, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	if len(fields) == 0 || fields[0] != IgnoreNextLine {
		return nil
	}
	fields = fields[1:]
	if i := slices.Index(fields, "--"); i >= 0 {
		fields = fields[:i]
	}
	return &Ignore{Rules: fields}
}

// ignores maps line numbers to the ignore comments that apply to them. It only
// covers the part of the file that can contain imports.
func ignores(src []byte) map[int]*Ignore {
	if !bytes.Contains(src, []byte(IgnoreNextLine)) {
		return nil
	}
	fset := token.NewFileSet()
	file := fset.AddFile("", -1, len(src))
	var s scanner.Scanner
	s.Init(file, src, nil, scanner.ScanComments)
	lines := map[int]*Ignore{}
	var pending *Ignore
	for {
		pos, tok, lit := s.Scan()
		switch tok {
		case token.EOF, token.FUNC, token.TYPE, token.VAR, token.CONST:
			return lines
		case token.COMMENT:
			if i := parseIgnore(lit); i != nil {
				pending = i
			}
		case token.SEMICOLON:
			// Usually inserted at the end of a line, so not the next code.
		default:
			if pending != nil {
				lines[file.PositionFor(pos, false).Line] = pending
				pending = nil
			}
		}
	}
}

// Imports returns the imports of a Go file. On a syntax error it returns the
// imports that could be read along with the error.
func Imports(path string) ([]Import, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.ImportsOnly)
	if f == nil {
		return nil, err
	}
	ignored := ignores(src)
	var imports []Import
	for _, spec := range f.Imports {
		p, uerr := strconv.Unquote(spec.Path.Value)
		if uerr != nil {
			continue // the parser has already reported it
		}
		// Ignore //line directives: they could point at another file.
		pos := fset.PositionFor(spec.Pos(), false)
		imports = append(imports, Import{Path: p, Pos: pos, Ignore: ignored[pos.Line]})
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
