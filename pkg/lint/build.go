package lint

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/aethiopicuschan/purego-lint/internal/golist"
	"github.com/aethiopicuschan/purego-lint/pkg/config"
	"github.com/aethiopicuschan/purego-lint/pkg/rule"
)

func env(t config.Target) golist.Env {
	return golist.Env{GOOS: t.GOOS, GOARCH: t.GOARCH, Cgo: t.Cgo, Tags: t.Tags}
}

// runBuild inspects the files the go command selects for one target.
func (l *linter) runBuild(ctx context.Context, t config.Target) error {
	pkgs, unmatched, err := golist.List(ctx, l.dir, env(t), l.patterns)
	if err != nil {
		return err
	}
	g := newGraph(pkgs)

	needsCgo := map[string]bool{}
	if !t.Cgo && (l.cfg.Enabled(rule.NoCgo) || len(l.cfg.Exclude.Files) > 0) {
		c := &cgoCheck{linter: l, target: t, off: g, found: needsCgo}
		if err := c.run(ctx); err != nil {
			return err
		}
		// A pattern matching only packages that need cgo is not a mistake.
		unmatched = slices.DeleteFunc(unmatched, func(w string) bool {
			return !slices.Contains(c.unmatched, w)
		})
	}
	for _, w := range unmatched {
		l.addError("", t.String(), w)
	}
	if len(g.order) == 0 && len(needsCgo) == 0 && len(unmatched) == 0 {
		l.addError("", t.String(), "no packages to inspect")
	}

	for _, p := range g.order {
		if !l.inspects(g, p) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if needsCgo[p.ImportPath] && len(p.GoFiles) == 0 {
			continue // there is nothing to inspect without cgo
		}
		l.checkPackage(g, p, t, nil)
	}
	return nil
}

// checkPackage checks the files of p, except for those in skip. The graph tells
// how the package gets into the build.
func (l *linter) checkPackage(g *graph, p *golist.Package, t config.Target, skip []string) {
	if p.Error != nil {
		l.addError(p.ImportPath, t.String(), p.Error.String())
	}
	files := func(lists ...[]string) []string {
		return slices.DeleteFunc(join(p.Dir, lists...), func(f string) bool { return slices.Contains(skip, f) })
	}
	s := fileSet{
		pkg:           p.ImportPath,
		via:           g.via(p.ImportPath),
		target:        t.String(),
		honorComments: g.honorsComments(g.pkgs[p.ImportPath]),
		goFiles:       files(p.GoFiles, p.CgoFiles),
		c:             files(p.CFiles, p.CXXFiles, p.MFiles, p.FFiles, p.SwigFiles, p.SwigCXXFiles),
		headers:       files(p.HFiles),
		asm:           files(p.SFiles),
		objects:       files(p.SysoFiles),
	}
	// Without C code in the build, headers are unused or belong to assembly.
	if len(s.c) == 0 && len(p.CgoFiles) == 0 {
		s.headers = nil
	}
	l.checkFiles(s)
}

func (l *linter) inspects(g *graph, p *golist.Package) bool {
	return !l.cfg.Exclude.MatchesPackage(p.ImportPath) && (l.cfg.Dependencies || !g.isDependency(p))
}

func join(dir string, lists ...[]string) []string {
	var paths []string
	for _, names := range lists {
		for _, name := range names {
			if !filepath.IsAbs(name) {
				name = filepath.Join(dir, name)
			}
			paths = append(paths, name)
		}
	}
	return paths
}
