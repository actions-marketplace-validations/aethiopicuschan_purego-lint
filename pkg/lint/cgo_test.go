package lint_test

import (
	"strings"
	"testing"

	"github.com/aethiopicuschan/purego-lint/pkg/config"
	"github.com/aethiopicuschan/purego-lint/pkg/rule"
)

// acceptCgo returns the ways to allow cgo in a package of example.com/m whose
// only cgo file is cgo.go.
func acceptCgo(pkg string) map[string]func(*config.Config) {
	path := "example.com/m/" + pkg
	return map[string]func(*config.Config){
		"exclude package": func(c *config.Config) { c.Exclude.Packages = []string{path} },
		"exclude file":    func(c *config.Config) { c.Exclude.Files = []string{pkg + "/cgo.go"} },
		"exception": func(c *config.Config) {
			c.Exceptions = []config.Exception{{Rule: rule.NoCgo, Package: path, Reason: "test"}}
		},
	}
}

func fallback(pkg, decls string) string {
	return "//go:build !cgo\n\npackage " + pkg + "\n\n" + decls + "\n"
}

func TestCauseInOtherPackage(t *testing.T) {
	dir := module(t, map[string]string{
		"go.mod":       depMod,
		"a/cgo.go":     cgoFile("a", "func New() int { return 1 }"),
		"a/a.go":       "package a\n",
		"b/cgo.go":     cgoFile("b", "func New() int { return 1 }"),
		"b/nocgo.go":   fallback("b", "func New() int { return 2 }"),
		"p/p.go":       "package p\n\nimport (\n\t\"example.com/m/a\"\n\t\"example.com/m/b\"\n)\n\nvar X = b.New() + a.New()\n",
		"q/q.go":       "package q\n\nimport \"example.com/m/a\"\n\nvar X = a.New()\n",
		"r/r.go":       "package r\n\nimport \"example.com/dep\"\n\nvar X = dep.F()\n",
		"dep/go.mod":   "module example.com/dep\n",
		"dep/cgo.go":   cgoFile("dep", "func F() int { return 1 }"),
		"dep/other.go": "package dep\n",
	})
	c := linux(false)
	r := run(t, dir, c)
	expect(t, r, "no-cgo example.com/m/a cgo.go:3", "no-cgo example.com/dep cgo.go:3")
	if m := r.Violations[1].Message; !strings.Contains(m, "p.go:8:21: undefined: a.New") {
		t.Errorf("message = %q", m)
	}
	// The package that does not compile is reported if the cause is not inspected.
	c.Dependencies = false
	expect(t, run(t, dir, c), "no-cgo example.com/m/a cgo.go:3", "no-cgo example.com/m/r r.go:5")

	for name, accept := range acceptCgo("a") {
		t.Run(name, func(t *testing.T) {
			c := linux(false)
			accept(c)
			r := run(t, dir, c)
			expect(t, r, "no-cgo example.com/dep cgo.go:3")
			if len(r.UnusedExceptions) > 0 {
				t.Errorf("unused exceptions = %+v", r.UnusedExceptions)
			}
		})
	}
}

func TestOtherRulesApplyToAcceptedFiles(t *testing.T) {
	dir := module(t, map[string]string{
		"a/cgo.go":        "package a\n\n" + ignoreComment + " no-cgo\n\nimport \"C\"\n\nimport (\n\t\"unsafe\"\n\t_ \"example.com/m/testdata/x\"\n)\n\nfunc F() uintptr { return unsafe.Sizeof(1) }\n",
		"a/x.c":           "",
		"a/a.go":          "package a\n\nfunc G() uintptr { return F() }\n",
		"testdata/x/x.go": "package x" + importUnsafe,
	})
	expect(t, run(t, dir, linux(false, rule.NoUnsafe)),
		"no-unsafe example.com/m/a cgo.go:8",
		"no-c-source example.com/m/a x.c:0",
		"no-unsafe example.com/m/testdata/x x.go:3")

	// An accepted file that nothing needs is not part of the build.
	dir = module(t, map[string]string{
		"a/cgo.go":   cgoFile("a", "import _ \"unsafe\"\n\nfunc F() {}"),
		"a/nocgo.go": fallback("a", "func F() {}"),
		"a/a.go":     "package a\n\nfunc G() { F() }\n",
	})
	c := linux(false, rule.NoUnsafe)
	acceptCgo("a")["exception"](c)
	r := run(t, dir, c)
	expect(t, r)
	if len(r.UnusedExceptions) != 1 {
		t.Errorf("unused exceptions = %+v", r.UnusedExceptions)
	}
}

func TestAcceptedPackageIsAvailableToImporters(t *testing.T) {
	dir := module(t, map[string]string{
		// The package name differs from the last element of the path.
		"foo/v2/cgo.go": cgoFile("foo", "type Cache[K comparable, V any] struct{ m map[K]V; n C.int }\n\ntype Base struct{}\n\nfunc New() int { return 1 }"),
		"b/cgo.go":      cgoFile("b", "func (T) H() {}"),
		"b/b.go":        "package b\n\ntype T struct{}\n",
		"p/p.go":        "package p\n\nimport (\n\t\"time\"\n\n\t_ \"example.com/m/b\"\n\t\"example.com/m/foo/v2\"\n)\n\nvar X foo.Cache[string, time.Time]\n\nvar Y = foo.New()\n",
	})
	expect(t, run(t, dir, linux(false)), "no-cgo example.com/m/foo/v2 cgo.go:3")
	for name, accept := range acceptCgo("foo/v2") {
		t.Run(name, func(t *testing.T) {
			c := linux(false)
			accept(c)
			expect(t, run(t, dir, c))
		})
	}

	t.Run("embedded type does not hide a missing method", func(t *testing.T) {
		dir := module(t, map[string]string{
			"a/cgo.go": cgoFile("a", "type Base struct{}"),
			"b/cgo.go": cgoFile("b", "func (T) H() {}"),
			"b/b.go":   "package b\n\ntype T struct{}\n",
			"p/p.go":   "package p\n\nimport (\n\t\"example.com/m/a\"\n\t\"example.com/m/b\"\n)\n\ntype S struct {\n\ta.Base\n\tb.T\n}\n\nvar _ interface{ H() } = S{}\n",
		})
		c := linux(false)
		c.Exclude.Packages = []string{"example.com/m/a"}
		expect(t, run(t, dir, c), "no-cgo example.com/m/b cgo.go:3")
	})
}

func TestMissingMethodCall(t *testing.T) {
	dir := module(t, map[string]string{
		"a/cgo.go": cgoFile("a", "func (T) H() {}"),
		"a/a.go":   "package a\n\ntype T struct{}\n\nfunc G() { T{}.H() }\n",
	})
	expect(t, run(t, dir, linux(false)), "no-cgo example.com/m/a cgo.go:3")
}

func TestAcceptedSwig(t *testing.T) {
	dir := module(t, map[string]string{"a.go": "package m\n\nfunc G() { Hello() }\n", "x.swig": "%module m\n"})
	c := linux(false)
	c.Exclude.Files = []string{"x.swig"}
	expect(t, run(t, dir, c))
}

func TestAcceptedPackageImportingOptionalCgo(t *testing.T) {
	dir := module(t, map[string]string{
		"go.mod":        depMod,
		"c.go":          "package m\n",
		"a/cgo.go":      cgoFile("a", "import (\n\t_ \"example.com/dep\"\n\t_ \"example.com/dep/only\"\n\t_ \"example.com/m/b\"\n)"),
		"b/b.go":        cgoFile("b", ""),
		"dep/go.mod":    "module example.com/dep\n",
		"dep/cgo.go":    cgoFile("dep", ""),
		"dep/nocgo.go":  fallback("dep", ""),
		"dep/only/o.go": cgoFile("only", ""),
	})
	for name, accept := range acceptCgo("a") {
		t.Run(name, func(t *testing.T) {
			c := linux(false)
			accept(c)
			expect(t, run(t, dir, c), "no-cgo example.com/m/b b.go:3", "no-cgo example.com/dep/only o.go:3")
		})
	}
}

func TestIgnoreCommentInMatchedDependency(t *testing.T) {
	dir := module(t, map[string]string{
		"go.mod":     depMod,
		"m.go":       "package m\n\nimport _ \"example.com/dep\"\n",
		"dep/go.mod": "module example.com/dep\n",
		"dep/d.go":   "package dep\n\n" + ignoreComment + "\nimport _ \"unsafe\"\n",
	})
	for _, pattern := range []string{"./...", "example.com/dep", "all"} {
		expect(t, run(t, dir, linux(false, rule.NoUnsafe), pattern), "no-unsafe example.com/dep d.go:4")
	}
}

func TestFileArguments(t *testing.T) {
	dir := module(t, map[string]string{
		"main.go": "package main\n\nimport _ \"example.com/m/a\"\n\nfunc main() {}\n",
		"a/a.go":  "package a\n\n" + ignoreComment + "\nimport _ \"unsafe\"\n",
		"a/b.go":  "package a" + importUnsafe,
	})
	c := linux(false, rule.NoUnsafe)
	c.Dependencies = false
	expect(t, run(t, dir, c, "main.go"), "no-unsafe example.com/m/a b.go:3")
}
