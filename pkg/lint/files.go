package lint

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/aethiopicuschan/purego-lint/internal/golist"
	"github.com/aethiopicuschan/purego-lint/internal/source"
	"github.com/aethiopicuschan/purego-lint/pkg/config"
)

// runFiles inspects every file of the main module and, when dependencies are
// included, every file in the directories of the packages it depends on.
func (l *linter) runFiles(ctx context.Context, targets []config.Target) error {
	if !slices.Equal(l.patterns, []string{"./..."}) {
		return errors.New(`files mode inspects the whole module and does not accept package patterns`)
	}
	mod, err := golist.MainModule(ctx, l.dir)
	if err != nil {
		return err
	}
	visited, err := l.walkModule(ctx, mod)
	if err != nil {
		return err
	}

	for _, t := range targets {
		g, err := moduleGraph(ctx, mod, t)
		if err != nil {
			return err
		}
		for _, p := range g.order {
			// The walk skips some directories, such as testdata, whose packages
			// are part of the build if something imports them.
			inModule := p.Module != nil && p.Module.Path == mod.Path
			if visited[p.ImportPath] || !inModule && !l.cfg.Dependencies || l.cfg.Exclude.MatchesPackage(p.ImportPath) {
				continue
			}
			if p.Dir == "" {
				if p.Error != nil {
					l.addError(p.ImportPath, t.String(), p.Error.String())
				}
				continue
			}
			visited[p.ImportPath] = true
			names, err := fileNames(p.Dir)
			if err != nil {
				return err
			}
			// Tests of these packages are never built by the main module.
			names = slices.DeleteFunc(names, func(name string) bool {
				return strings.HasSuffix(name, "_test.go")
			})
			l.checkDir(fileSet{pkg: p.ImportPath, via: g.via(p.ImportPath), honorComments: inModule}, p.Dir, names)
		}
	}
	return nil
}

// moduleGraph returns the packages of mod and everything they import,
// including the imports of their tests.
func moduleGraph(ctx context.Context, mod *golist.Module, t config.Target) (*graph, error) {
	patterns := []string{"./..."}
	pkgs, _, err := golist.List(ctx, mod.Dir, env(t), patterns)
	if err != nil {
		return nil, err
	}
	listed := map[string]bool{}
	for _, p := range pkgs {
		listed[p.ImportPath] = true
	}
	testOnly := map[string]bool{}
	for _, p := range pkgs {
		if p.DepOnly {
			continue
		}
		for _, path := range slices.Concat(p.TestImports, p.XTestImports) {
			if path != "C" && !listed[path] && !testOnly[path] {
				testOnly[path] = true
				patterns = append(patterns, path)
			}
		}
	}
	if len(testOnly) > 0 {
		if pkgs, _, err = golist.List(ctx, mod.Dir, env(t), patterns); err != nil {
			return nil, err
		}
	}
	for _, p := range pkgs {
		if testOnly[p.ImportPath] {
			p.DepOnly = true
		} else if !p.DepOnly {
			p.Imports = slices.Concat(p.Imports, p.TestImports, p.XTestImports)
		}
	}
	return newGraph(pkgs), nil
}

// walkModule checks all directories the go command considers part of mod and
// returns their import paths.
func (l *linter) walkModule(ctx context.Context, mod *golist.Module) (map[string]bool, error) {
	ignores, err := golist.Ignored(ctx, mod)
	if err != nil {
		return nil, err
	}
	// WalkDir does not follow a root that is a symbolic link.
	root, err := filepath.EvalSymlinks(mod.Dir)
	if err != nil {
		return nil, err
	}
	visited := map[string]bool{}
	err = filepath.WalkDir(root, func(dir string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			return err
		}
		slashed := filepath.ToSlash(rel)
		if rel != "." {
			if name := d.Name(); ignored(name) || name == "testdata" || name == "vendor" || matchesIgnore(ignores, slashed) {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
				return filepath.SkipDir // a nested module
			}
		}
		names, err := fileNames(dir)
		if err != nil {
			return err
		}
		pkg := path.Join(mod.Path, slashed)
		visited[pkg] = true
		if !l.cfg.Exclude.MatchesPackage(pkg) {
			l.checkDir(fileSet{pkg: pkg, honorComments: true}, filepath.Join(mod.Dir, rel), names)
		}
		return nil
	})
	return visited, err
}

// matchesIgnore reports whether a directory, relative to the module root, is
// named by an ignore directive. Directives starting with "./" are relative to
// the root, and others match at any depth.
func matchesIgnore(ignores []string, rel string) bool {
	return slices.ContainsFunc(ignores, func(i string) bool {
		if rooted, ok := strings.CutPrefix(i, "./"); ok {
			return rel == path.Clean(rooted)
		}
		i = path.Clean(i)
		return rel == i || strings.HasSuffix(rel, "/"+i)
	})
}

// fileNames returns the names of the files in dir, including linked ones.
func fileNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if isFile(dir, e) {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// checkDir adds the named files in dir to s and checks them.
func (l *linter) checkDir(s fileSet, dir string, names []string) {
	for _, name := range names {
		if ignored(name) {
			continue
		}
		file := filepath.Join(dir, name)
		switch source.Classify(name) {
		case source.Go:
			s.goFiles = append(s.goFiles, file)
		case source.C:
			s.c = append(s.c, file)
		case source.Header:
			s.headers = append(s.headers, file)
		case source.Assembly:
			s.asm = append(s.asm, file)
		case source.Object:
			s.objects = append(s.objects, file)
		}
	}
	// Headers next to assembly, and no C, are included by the assembly.
	if len(s.asm) > 0 && len(s.c) == 0 && !importsC(s.goFiles) {
		s.headers = nil
	}
	l.checkFiles(s)
}

func importsC(files []string) bool {
	return slices.ContainsFunc(files, func(f string) bool {
		imports, _ := source.Imports(f)
		return slices.ContainsFunc(imports, func(i source.Import) bool { return i.Path == "C" })
	})
}

// ignored reports whether the go command skips a file or directory name.
func ignored(name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
}

// isFile reports whether e is a regular file or a symbolic link to one.
func isFile(dir string, e fs.DirEntry) bool {
	if e.Type()&fs.ModeSymlink != 0 {
		info, err := os.Stat(filepath.Join(dir, e.Name()))
		return err == nil && info.Mode().IsRegular()
	}
	return e.Type().IsRegular()
}
