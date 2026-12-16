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

func cgoFile(pkg, decls string) string {
	return "package " + pkg + "\n\nimport \"C\"\n\n" + decls + "\n"
}

func TestSuppressedPackageDoesNotHideImporters(t *testing.T) {
	dir := module(t, map[string]string{
		"a/cgo.go": cgoFile("a", "func F() {}"),
		"a/a.go":   "package a\n\nfunc G() { F() }\n",
		"b/cgo.go": cgoFile("b", "func H() {}"),
		"b/b.go":   "package b\n\nimport \"example.com/m/a\"\n\nfunc K() { H(); a.G() }\n",
	})
	configs := map[string]func(*config.Config){
		"package": func(c *config.Config) { c.Exclude.Packages = []string{"example.com/m/a"} },
		"file":    func(c *config.Config) { c.Exclude.Files = []string{"a/cgo.go"} },
		"exception": func(c *config.Config) {
			c.Exceptions = []config.Exception{{Rule: rule.NoCgo, Package: "example.com/m/a", Reason: "test"}}
		},
	}
	for name, configure := range configs {
		t.Run(name, func(t *testing.T) {
			c := linux(false)
			configure(c)
			expect(t, run(t, dir, c), "no-cgo example.com/m/b cgo.go:3")
		})
	}
	expect(t, run(t, dir, linux(false)), "no-cgo example.com/m/a cgo.go:3", "no-cgo example.com/m/b cgo.go:3")
}

func TestExcludedFileDoesNotHideOtherErrors(t *testing.T) {
	names, calls := "", ""
	for _, r := range "ABCDEFGIJKLMNOP" {
		names += "func F" + string(r) + "() {}\n"
		calls += "F" + string(r) + "(); "
	}
	c := linux(false)
	c.Exclude.Files = []string{"a/cgo1.go"}
	dir := module(t, map[string]string{
		"a/cgo1.go": cgoFile("a", names),
		"a/cgo2.go": cgoFile("a", "func H() {}"),
		"a/a.go":    "package a\n\nfunc G() { " + calls + "H() }\n",
	})
	expect(t, run(t, dir, c), "no-cgo example.com/m/a cgo2.go:3")

	dir = module(t, map[string]string{
		"a/cgo1.go": cgoFile("a", names),
		"a/cgo2.go": cgoFile("a", "func H() {}"),
		"a/a.go":    "package a\n\nfunc G() { FA(); Typo() }\n",
	})
	if r := run(t, dir, c); len(r.Violations) != 0 || len(r.Errors) != 1 {
		t.Errorf("violations = %+v, errors = %+v", r.Violations, r.Errors)
	}
}

func TestExcludeCgoFileWithRuleDisabled(t *testing.T) {
	dir := module(t, map[string]string{
		"a/cgo.go": cgoFile("a", ""),
		"b/b.go":   "package b\n\nimport _ \"example.com/m/a\"\n",
	})
	c := linux(false)
	c.Rules[rule.NoCgo] = false
	if r := run(t, dir, c); len(r.Errors) == 0 {
		t.Error("expected an error without excludes")
	}
	c.Exclude.Files = []string{"a/**"}
	expect(t, run(t, dir, c))
}

func TestExcludedFileUsingCgoPackage(t *testing.T) {
	dir := module(t, map[string]string{
		"a/cgo.go": cgoFile("a", "func F() {}"),
		"a/a.go":   "package a\n",
		"b/c.go":   "package b\n",
		"b/b.go":   "package b\n\nimport \"example.com/m/a\"\n\nvar K int = \"s\"\n\nfunc G() { a.F() }\n",
	})
	c := linux(false)
	c.Exclude.Files = []string{"b/b.go"}
	expect(t, run(t, dir, c))
}

func TestExcludedCgoPackageImportsAreInspected(t *testing.T) {
	dir := module(t, map[string]string{
		"a/cgo.go":        cgoFile("a", "") + "\nimport _ \"example.com/m/testdata/x\"\n",
		"b/b.go":          "package b\n",
		"testdata/x/x.go": "package x" + importUnsafe,
	})
	c := linux(false, rule.NoUnsafe)
	c.Exclude.Packages = []string{"example.com/m/a"}
	expect(t, run(t, dir, c), "no-unsafe example.com/m/testdata/x x.go:3")
}

func TestExcludeFilesInWorkspaceRoot(t *testing.T) {
	dir := t.TempDir()
	mods := module(t, map[string]string{
		"go.mod":     "module example.com/unused\n",
		"w/go.work":  "go 1.21\n\nuse ./a\nuse ./b\n",
		"w/a/go.mod": "module example.com/a\n\ngo 1.21\n",
		"w/a/a.go":   "package a" + importUnsafe,
		"w/b/go.mod": "module example.com/b\n\ngo 1.21\n",
		"w/b/b.go":   "package b" + importUnsafe,
	})
	// Move the workspace out of the module that the helper creates.
	work := filepath.Join(dir, "w")
	if err := os.Rename(filepath.Join(mods, "w"), work); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOWORK", "")
	c := linux(false, rule.NoUnsafe)
	c.Exclude.Files = []string{"a/*.go"}
	expect(t, run(t, work, c, "./a/...", "./b/..."), "no-unsafe example.com/b b.go:3")
}

func TestExcludeFilesThroughDifferentLinks(t *testing.T) {
	dir := module(t, map[string]string{
		"a.go":       "package m\n\nimport _ \"example.com/dep\"\n",
		"dep/go.mod": "module example.com/dep\n",
		"dep/d.go":   "package dep" + importUnsafe,
	})
	gomod := mod + "\nrequire example.com/dep v0.0.0\n\nreplace example.com/dep => " + filepath.ToSlash(dir) + "/dep\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(gomod), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	t.Setenv("PWD", link)
	c := linux(false, rule.NoUnsafe)
	c.Exclude.Files = []string{"dep/**"}
	expect(t, run(t, link, c))
}
