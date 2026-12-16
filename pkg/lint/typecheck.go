package lint

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
)

// sources caches parsed files, so that a package can be type-checked with
// different sets of files.
type sources struct {
	fset  *token.FileSet
	files map[string]*ast.File
}

func newSources() *sources {
	return &sources{fset: token.NewFileSet(), files: map[string]*ast.File{}}
}

// parse returns the syntax tree of a file, or nil if it cannot be read. Syntax
// errors are not reported, because go list already does.
func (s *sources) parse(name string, bodies bool) *ast.File {
	f, ok := s.files[name]
	if !ok {
		f, _ = parser.ParseFile(s.fset, name, nil, parser.SkipObjectResolution)
		if f != nil && !bodies {
			for _, d := range f.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok {
					fn.Body = nil // save memory
				}
			}
		}
		s.files[name] = f
	}
	return f
}

// name returns the file that contains pos, ignoring line directives.
func (s *sources) name(pos token.Pos) string {
	if f := s.fset.File(pos); f != nil {
		return f.Name()
	}
	return ""
}

// checkInput is what the type checker needs to know about a package.
type checkInput struct {
	files []string
	// resolve maps the path in an import declaration to an import path.
	resolve map[string]string
	// full enables checking function bodies and reporting the results.
	full bool
	// standard is set for packages of the standard library.
	standard bool
}

// typeError is an error found by the type checker.
type typeError struct {
	pos     token.Pos
	message string
}

// typeChecker type-checks packages from source. Unlike the go command, it goes
// on after errors, both within a package and in the packages importing it.
type typeChecker struct {
	*sources
	sizes types.Sizes
	// input returns the files of a package, or nil if it is not available.
	input func(path string) *checkInput
	done  map[string]*types.Package
	// errors and uses hold the results for packages that are fully checked.
	errors map[string][]typeError
	uses   map[string]map[*ast.Ident]types.Object
}

func newTypeChecker(s *sources, goarch string, input func(string) *checkInput) *typeChecker {
	return &typeChecker{
		sources: s,
		sizes:   types.SizesFor("gc", goarch),
		input:   input,
		done:    map[string]*types.Package{},
		errors:  map[string][]typeError{},
		uses:    map[string]map[*ast.Ident]types.Object{},
	}
}

var errUnavailable = errors.New("package is not available")

// check type-checks a package and everything it imports. The returned package
// can be incomplete.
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
	in := c.input(path)
	if in == nil {
		return nil, errUnavailable
	}
	var files []*ast.File
	for _, name := range in.files {
		if f := c.parse(name, !in.standard); f != nil {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return nil, errUnavailable
	}
	info := &types.Info{}
	if in.full {
		info.Uses = map[*ast.Ident]types.Object{}
		c.uses[path] = info.Uses
	}
	conf := types.Config{
		IgnoreFuncBodies: !in.full,
		FakeImportC:      true,
		Sizes:            c.sizes,
		Importer: importerFunc(func(path string) (*types.Package, error) {
			if mapped, ok := in.resolve[path]; ok {
				path = mapped
			}
			return c.check(path)
		}),
		Error: func(err error) {
			var terr types.Error
			if in.full && errors.As(err, &terr) {
				c.errors[path] = append(c.errors[path], typeError{terr.Pos, terr.Msg})
			}
		},
	}
	pkg, _ := conf.Check(path, c.fset, files, info)
	if pkg == nil {
		return nil, errUnavailable
	}
	// Importers only see a package as usable if it is complete.
	pkg.MarkComplete()
	c.done[path] = pkg
	return pkg, nil
}

type importerFunc func(string) (*types.Package, error)

func (f importerFunc) Import(path string) (*types.Package, error) { return f(path) }

// declared returns what a file adds to its package. Methods, fields and
// interface methods are named "Type.member".
func declared(f *ast.File) map[token.Pos]string {
	names := map[token.Pos]string{}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			name := d.Name.Name
			if d.Recv != nil {
				name = receiver(d.Recv) + "." + name
			}
			names[d.Name.Pos()] = name
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch spec := spec.(type) {
				case *ast.ValueSpec:
					for _, id := range spec.Names {
						names[id.Pos()] = id.Name
					}
				case *ast.TypeSpec:
					names[spec.Name.Pos()] = spec.Name.Name
					ast.Inspect(spec.Type, func(n ast.Node) bool {
						if field, ok := n.(*ast.Field); ok {
							for _, id := range field.Names {
								names[id.Pos()] = spec.Name.Name + "." + id.Name
							}
						}
						return true
					})
				}
			}
		}
	}
	return names
}

// receiver returns the name of a method's receiver type.
func receiver(recv *ast.FieldList) string {
	if len(recv.List) == 0 {
		return ""
	}
	expr := recv.List[0].Type
	for {
		switch e := expr.(type) {
		case *ast.ParenExpr:
			expr = e.X
		case *ast.StarExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.Ident:
			return e.Name
		default:
			return ""
		}
	}
}
