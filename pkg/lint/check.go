package lint

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/aethiopicuschan/purego-lint/internal/source"
	"github.com/aethiopicuschan/purego-lint/pkg/rule"
)

// fileSet is the files of one package, grouped by kind, as absolute paths.
type fileSet struct {
	pkg    string
	via    []string
	target string
	// dependency disables ignore comments, so that other modules cannot
	// exempt themselves.
	dependency bool
	goFiles    []string
	c          []string
	headers    []string
	asm        []string
	objects    []string
}

func (l *linter) checkFiles(s fileSet) {
	for _, files := range []*[]string{&s.goFiles, &s.c, &s.headers, &s.asm, &s.objects} {
		*files = slices.DeleteFunc(*files, l.excludesFile)
	}
	whole := func(id rule.ID, kind string, files []string) {
		for _, f := range files {
			l.add(Violation{
				Rule: id, Package: s.pkg, File: f, Via: s.via,
				Message: fmt.Sprintf("%s %s is not allowed", kind, filepath.Base(f)),
			}, s.target)
		}
	}
	whole(rule.NoCSource, "C source file", s.c)
	whole(rule.NoCSource, "C header file", s.headers)
	whole(rule.NoAssembly, "assembly file", s.asm)
	whole(rule.NoBinaryObject, "binary object", s.objects)

	if !l.cfg.Enabled(rule.NoCgo) && !l.cfg.Enabled(rule.NoUnsafe) {
		return
	}
	for _, f := range s.goFiles {
		imports, err := source.Imports(f)
		if err != nil {
			l.addError(s.pkg, s.target, err.Error())
		}
		for _, i := range imports {
			v := Violation{
				Package: s.pkg, File: f, Via: s.via,
				Line: i.Pos.Line, Column: i.Pos.Column,
				Message: fmt.Sprintf("import %q is not allowed", i.Path),
			}
			switch i.Path {
			case "C":
				v.Rule = rule.NoCgo
			case "unsafe":
				v.Rule = rule.NoUnsafe
			default:
				continue
			}
			if !s.dependency && i.Ignore != nil {
				for _, id := range i.Ignore.Rules {
					if _, ok := rule.Lookup(rule.ID(id)); !ok {
						l.addError(s.pkg, s.target, fmt.Sprintf("%s: unknown rule %q in ignore comment", i.Pos, id))
					}
				}
				if i.Ignore.Matches(string(v.Rule)) {
					continue
				}
			}
			l.add(v, s.target)
		}
	}
}
