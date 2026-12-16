package lint

import (
	"slices"

	"github.com/aethiopicuschan/purego-lint/internal/golist"
)

// graph is the import graph of the packages outside the standard library.
type graph struct {
	order []*golist.Package
	pkgs  map[string]*golist.Package
	// all also contains the standard library.
	all map[string]*golist.Package
	// parent links each package to its importer on a shortest chain from a
	// package matched by the patterns.
	parent map[string]string
	// modules holds the paths of the modules owning matched packages.
	modules map[string]bool
	// fileArguments is set if the patterns name Go files. The go command does
	// not tell which module these belong to.
	fileArguments bool
}

func newGraph(pkgs []*golist.Package) *graph {
	g := &graph{all: map[string]*golist.Package{}, pkgs: map[string]*golist.Package{}, parent: map[string]string{}, modules: map[string]bool{}}
	for _, p := range pkgs {
		g.all[p.ImportPath] = p
		if !p.Standard {
			g.order = append(g.order, p)
			g.pkgs[p.ImportPath] = p
		}
	}
	var queue []*golist.Package
	for _, p := range g.order {
		if !p.DepOnly {
			g.parent[p.ImportPath] = ""
			queue = append(queue, p)
			if p.Module != nil {
				g.modules[p.Module.Path] = true
			} else {
				g.fileArguments = true
			}
		}
	}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		for _, dep := range g.imports(p) {
			if _, seen := g.parent[dep.ImportPath]; !seen {
				g.parent[dep.ImportPath] = p.ImportPath
				queue = append(queue, dep)
			}
		}
	}
	return g
}

func (g *graph) imports(p *golist.Package) []*golist.Package {
	var deps []*golist.Package
	for _, path := range p.Imports {
		if mapped, ok := p.ImportMap[path]; ok {
			path = mapped
		}
		if dep, ok := g.pkgs[path]; ok {
			deps = append(deps, dep)
		}
	}
	return deps
}

// via returns the import chain ending at path, or nil for matched packages.
func (g *graph) via(path string) []string {
	if g.parent[path] == "" {
		return nil
	}
	var chain []string
	for path != "" {
		chain = append(chain, path)
		path = g.parent[path]
	}
	slices.Reverse(chain)
	return chain
}

// reachable returns p and everything it transitively imports.
func (g *graph) reachable(p *golist.Package) []*golist.Package {
	seen := map[*golist.Package]bool{p: true}
	list := []*golist.Package{p}
	for i := 0; i < len(list); i++ {
		for _, dep := range g.imports(list[i]) {
			if !seen[dep] {
				seen[dep] = true
				list = append(list, dep)
			}
		}
	}
	return list
}

// isDependency reports whether p was only reached through imports and belongs
// to a module that owns none of the packages matched by the patterns.
func (g *graph) isDependency(p *golist.Package) bool {
	if !p.DepOnly {
		return false
	}
	if p.Module == nil {
		return true
	}
	return !g.modules[p.Module.Path] && (!g.fileArguments || !p.Module.Main)
}

// honorsComments reports whether ignore comments in p have an effect. Other
// modules cannot exempt themselves, even if the patterns match them.
func (g *graph) honorsComments(p *golist.Package) bool {
	return !g.isDependency(p) && (p.Module == nil || p.Module.Main)
}
