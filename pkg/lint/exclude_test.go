package lint

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aethiopicuschan/purego-lint/pkg/config"
	"github.com/aethiopicuschan/purego-lint/pkg/rule"
)

const importUnsafe = "\n\nimport _ \"unsafe\"\n"

func TestExclude(t *testing.T) {
	dir := module(t, map[string]string{
		"go.mod":      depMod,
		"a/a.go":      "package a" + importUnsafe,
		"a/gen.go":    "package a" + importUnsafe,
		"a/a_amd64.s": "",
		"b/b.go":      "package b\n\nimport _ \"example.com/dep/x\"\n",
		"b/c/c.go":    "package c" + importUnsafe,
		"dep/go.mod":  "module example.com/dep\n",
		"dep/x/x.go":  "package x" + importUnsafe + "\nimport _ \"example.com/dep/y\"\n",
		"dep/y/y.go":  "package y" + importUnsafe,
	})
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		link = dir
	}
	for _, mode := range []config.Mode{config.ModeBuild, config.ModeFiles} {
		t.Run(string(mode), func(t *testing.T) {
			c := linux(false, rule.NoUnsafe, rule.NoAssembly)
			c.Mode = mode
			c.Exclude = config.Exclude{
				Packages: []string{"example.com/m/b/...", "example.com/dep/x"},
				Files:    []string{"**/gen.go", "a/*.s"},
			}
			for _, d := range []string{dir, link} {
				t.Setenv("PWD", d)
				expect(t, run(t, d, c),
					"no-unsafe example.com/m/a a.go:3",
					"no-unsafe example.com/dep/y y.go:3")
			}
		})
	}
}

func TestExcludeCgo(t *testing.T) {
	cgo := "package a\n\nimport \"C\"\n\nfunc F() {}\n"
	for name, files := range map[string]map[string]string{
		"only package":     {"a/cgo.go": cgo},
		"imported package": {"a/cgo.go": cgo, "b/b.go": "package b\n\nimport _ \"example.com/m/a\"\n"},
		"missing symbol":   {"a/cgo.go": cgo, "a/a.go": "package a\n\nfunc G() { F() }\n"},
		"missing symbol in importer": {
			"a/cgo.go": cgo, "a/a.go": "package a\n",
			"b/b.go": "package b\n\nimport \"example.com/m/a\"\n\nfunc G() { a.F() }\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := module(t, files)
			if len(run(t, dir, linux(false)).Violations) == 0 {
				t.Error("expected a violation without excludes")
			}
			for _, e := range []config.Exclude{
				{Files: []string{"a/cgo.go"}},
				{Packages: []string{"example.com/m/a"}},
			} {
				c := linux(false)
				c.Exclude = e
				expect(t, run(t, dir, c))
			}
		})
	}
	t.Run("other cgo files are still reported", func(t *testing.T) {
		dir := module(t, map[string]string{
			"a/cgo.go": cgo, "a/a.go": "package a\n\nfunc G() { F() }\n",
			"b/cgo.go": "package b\n\nimport \"C\"\n\nfunc F() {}\n", "b/b.go": "package b\n\nfunc G() { F() }\n",
		})
		c := linux(false)
		c.Exclude.Files = []string{"a/cgo.go"}
		expect(t, run(t, dir, c), "no-cgo example.com/m/b cgo.go:3")
	})
}

func TestExcludedFileIsNotParsed(t *testing.T) {
	dir := module(t, map[string]string{"a.go": "package m\n", "broken.go": "package (\n"})
	c := files(linux(false))
	c.Exclude.Files = []string{"broken.go"}
	expect(t, run(t, dir, c))
}
