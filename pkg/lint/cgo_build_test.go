package lint_test

import (
	"strings"
	"testing"

	"github.com/aethiopicuschan/purego-lint/pkg/config"
	"github.com/aethiopicuschan/purego-lint/pkg/rule"
)

// Each module builds with cgo enabled, and fails to build without it unless
// want is empty.
func TestBuildNeedsCgo(t *testing.T) {
	for name, tt := range map[string]struct {
		files map[string]string
		want  []string
	}{
		"main function": {map[string]string{
			"cgo.go": cgoFile("main", "func main() { helper() }"),
			"h.go":   "package main\n\nfunc helper() {}\n",
		}, []string{"no-cgo example.com/m cgo.go:3"}},
		"main function in tagged file": {map[string]string{
			"main.go": "//go:build cgo\n\npackage main\n\nfunc main() {}\n",
			"doc.go":  "package main\n",
		}, []string{"no-cgo example.com/m main.go:0"}},
		"tagged assembly": {map[string]string{
			"a.go": "package m\n\nfunc F()\n",
			"a.s":  "//go:build cgo\n",
		}, []string{"no-cgo example.com/m a.s:0"}},
		"assembly with fallback": {map[string]string{
			"a.go":     "package m\n\nfunc F()\n",
			"a.s":      "//go:build cgo\n",
			"nocgo.s":  "//go:build !cgo\n",
			"other.go": "package m\n",
		}, nil},
		"linknamed function": {map[string]string{
			"a.go": "package m\n\nimport _ \"unsafe\"\n\n//go:linkname nanotime runtime.nanotime\nfunc nanotime() int64\n",
			"a.s":  "//go:build cgo\n",
		}, nil},
		"renamed import": {map[string]string{
			"a/cgo.go": cgoFile("a", "func New() int { return 1 }"), "a/a.go": "package a\n",
			"b/cgo.go": cgoFile("b", "func New() int { return 1 }"), "b/b.go": "package b\n",
			"p/p.go": "package p\n\nimport (\n\t_ \"example.com/m/a\"\n\tx \"example.com/m/b\"\n)\n\nvar X = x.New()\n",
		}, []string{"no-cgo example.com/m/b cgo.go:3"}},
		"dot import": {map[string]string{
			"a/cgo.go": cgoFile("a", "func New() int { return 1 }"), "a/a.go": "package a\n",
			"p/p.go": "package p\n\nimport . \"example.com/m/a\"\n\nvar X = New()\n",
		}, []string{"no-cgo example.com/m/a cgo.go:3"}},
		"same method name": {map[string]string{
			"a/cgo.go": cgoFile("a", "func (T) Close() {}"), "a/a.go": "package a\n\ntype T struct{}\n",
			"p/cgo.go": cgoFile("p", "type opt struct{}\n\nfunc (opt) Close() {}"),
			"p/p.go":   "package p\n\nimport \"example.com/m/a\"\n\nfunc G() { a.T{}.Close() }\n",
		}, []string{"no-cgo example.com/m/a cgo.go:3"}},
		"promoted method": {map[string]string{
			"a/cgo.go": cgoFile("a", "import \"sync\"\n\ntype T struct{ sync.Mutex }"), "a/a.go": "package a\n",
			"p/p.go": "package p\n\nimport \"example.com/m/a\"\n\ntype S struct{ a.T }\n\nfunc G(s *S) { s.Lock() }\n",
		}, []string{"no-cgo example.com/m/a cgo.go:3"}},
		"promoted by the fallback": {map[string]string{
			"a/cgo.go":   cgoFile("a", "type T struct{}\n\nfunc (T) Close() {}"),
			"a/nocgo.go": fallback("a", "type base struct{}\n\nfunc (base) Close() {}\n\ntype T struct{ base }"),
			"p/p.go":     "package p\n\nimport \"example.com/m/a\"\n\nfunc G() { a.T{}.Close() }\n",
		}, nil},
		"different fallback": {map[string]string{
			"a/cgo.go":   cgoFile("a", "func F(int) {}"),
			"a/nocgo.go": fallback("a", "func F() {}"),
			"p/p.go":     "package p\n\nimport \"example.com/m/a\"\n\nfunc G() { a.F(1) }\n",
		}, []string{"no-cgo example.com/m/p p.go:5"}},
		"missing field": {map[string]string{
			"a/cgo.go":   cgoFile("a", "type T struct{ X int }"),
			"a/nocgo.go": fallback("a", "type T struct{}"),
			"p/p.go":     "package p\n\nimport \"example.com/m/a\"\n\nvar V = a.T{X: 1}\n",
		}, []string{"no-cgo example.com/m/a cgo.go:3"}},
		"array length": {map[string]string{
			"cgo.go": cgoFile("m", "const Lim = 4"),
			"a.go":   "package m\n\nvar Arr [Lim]int\n",
		}, []string{"no-cgo example.com/m cgo.go:3"}},
		"generic method": {map[string]string{
			"cgo.go": cgoFile("m", "func (*T[K]) H() {}"),
			"a.go":   "package m\n\ntype T[K any] struct{}\n\nfunc G(t *T[int]) { t.H() }\n",
		}, []string{"no-cgo example.com/m cgo.go:3"}},
	} {
		t.Run(name, func(t *testing.T) {
			expect(t, run(t, module(t, tt.files), linux(false)), tt.want...)
		})
	}
}

// These fail to build regardless of cgo, so cgo is not to blame.
func TestUnrelatedErrorsAreNotAttributed(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"unexported name of another package": {
			"a/cgo.go": cgoFile("a", "func helper() {}"), "a/a.go": "package a\n",
			"p/p.go": "package p\n\nimport _ \"example.com/m/a\"\n\nfunc G() { helper() }\n",
		},
		"method of another type": {
			"cgo.go":   cgoFile("m", "type h struct{}\n\nfunc (h) String() string { return \"\" }"),
			"nocgo.go": fallback("m", "type h struct{}"),
			"a.go":     "package m\n\ntype T struct{}\n\nvar _ interface{ String() string } = T{}\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			expect(t, run(t, module(t, files), linux(false)))
		})
	}
}

func TestAcceptedCTypes(t *testing.T) {
	dir := module(t, map[string]string{
		"a/cgo.go": cgoFile("a", "type Status C.int\n\ntype Ptr *C.pt\n\nconst Red Status = C.RED\n\nconst N = C.N\n\nfunc Get() Status { return 0 }\n\nfunc P() Ptr { return nil }\n\nfunc F() C.int { return 1 }"),
		"p/p.go": `package p

import "example.com/m/a"

var M = map[a.Status]int{a.Red: 1}

var X [a.N]int

func OK(s a.Status) bool {
	s++
	s |= 4
	return a.Get() == 0 && a.P() == nil && int(a.F()) == int(s) && s == a.Status(3)
}
`,
		// The same uses in a file that is only built without cgo.
		"q/q.go":     "package q\n",
		"q/nocgo.go": fallback("q", "import \"example.com/m/a\"\n\nvar OK = a.Get() == 0 && int(a.F()) == 1"),
	})
	expect(t, run(t, dir, linux(false)), "no-cgo example.com/m/a cgo.go:3")
	for name, accept := range acceptCgo("a") {
		t.Run(name, func(t *testing.T) {
			c := linux(false)
			accept(c)
			expect(t, run(t, dir, c))
		})
	}
}

func TestAcceptedFilesNeedOtherCgo(t *testing.T) {
	dir := module(t, map[string]string{
		"go.mod":        depMod,
		"a/cgo.go":      cgoFile("a", "import (\n\t\"example.com/dep\"\n\t_ \"example.com/dep/rt\"\n\t\"example.com/m/b\"\n)\n\nfunc New() b.T { b.New(); dep.G(); return b.T{} }"),
		"a/a.go":        "package a\n\nvar X = New().Foo()\n",
		"b/cgo.go":      cgoFile("b", "func New() {}"),
		"b/cgo2.go":     cgoFile("b", "func (T) Foo() int { return 1 }"),
		"b/b.go":        "package b\n\ntype T struct{}\n",
		"dep/go.mod":    "module example.com/dep\n",
		"dep/cgo.go":    cgoFile("dep", "func F() int { return 1 }"),
		"dep/d.go":      "package dep\n\nvar X = F()\n\nfunc G() {}\n",
		"dep/rt/rt.go":  "package rt\n\nimport _ \"runtime/cgo\"\n",
		"dep/rt/doc.go": "package rt\n",
	})
	for name, accept := range acceptCgo("a") {
		t.Run(name, func(t *testing.T) {
			c := linux(false)
			accept(c)
			// The imported packages are always inspected, but what excluded code
			// needs is not reported.
			want := []string{"no-cgo example.com/dep cgo.go:3", "no-cgo example.com/dep/rt rt.go:3"}
			if name != "exclude package" {
				want = append(want, "no-cgo example.com/m/b cgo2.go:3") // needed by a.go
			}
			if name == "exception" {
				want = append(want, "no-cgo example.com/m/b cgo.go:3")
			}
			r := run(t, dir, c)
			expect(t, r, want...)
			if len(r.UnusedExceptions) > 0 {
				t.Errorf("unused exceptions = %+v", r.UnusedExceptions)
			}
		})
	}
}

func TestExceptionIsUsed(t *testing.T) {
	for name, tt := range map[string]struct {
		files map[string]string
		want  []string
	}{
		"interface": {map[string]string{
			"cgo.go": cgoFile("m", "import _ \"unsafe\"\n\nfunc (T) H() {}"),
			"a.go":   "package m\n\ntype T struct{}\n\nvar _ interface{ H() } = T{}\n",
		}, []string{"no-unsafe example.com/m cgo.go:5"}},
		"swig": {map[string]string{
			"x.swig": "%module m\n",
			"a.go":   "package m\n\nfunc G() { Hello() }\n",
		}, []string{"no-c-source example.com/m x.swig:0"}},
		"different fallback": {map[string]string{
			"cgo.go":   cgoFile("m", "func F(int) {}"),
			"nocgo.go": fallback("m", "func F() {}"),
			"a.go":     "package m\n\nfunc G() { F(1) }\n",
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			c := linux(false, rule.NoUnsafe)
			c.Exceptions = []config.Exception{{Rule: rule.NoCgo, Package: "example.com/m", Reason: "test"}}
			r := run(t, module(t, tt.files), c)
			expect(t, r, tt.want...)
			if len(r.UnusedExceptions) > 0 {
				t.Errorf("unused exceptions = %+v", r.UnusedExceptions)
			}
		})
	}
}

func TestAcceptedFileConflictsWithFallback(t *testing.T) {
	dir := module(t, map[string]string{
		"a/cgo.go":   cgoFile("a", "import \"errors\"\n\nfunc (t *T) Fd() int { return 1 }\n\nfunc Open() error { return errors.New(\"x\") }\n\ntype T struct{}"),
		"a/nocgo.go": fallback("a", "type errors []error\n\ntype C struct{}\n\ntype T struct{ Fd int }\n\nfunc Open() error { var e errors; _ = e; var i int = T{}.Fd; _ = i; return nil }"),
		"a/a.go":     "package a\n",
	})
	for name, accept := range acceptCgo("a") {
		t.Run(name, func(t *testing.T) {
			c := linux(false)
			accept(c)
			expect(t, run(t, dir, c))
		})
	}
}

func TestAcceptedPackageIsNotReportedTwice(t *testing.T) {
	dir := module(t, map[string]string{
		"go.mod":           depMod,
		"mid/mid.go":       "package mid\n\nimport _ \"example.com/dep\"\n",
		"a/a.go":           "package a\n",
		"a/cgo.go":         cgoFile("a", "import _ \"example.com/dep\""),
		"dep/go.mod":       "module example.com/dep\n",
		"dep/cgo.go":       cgoFile("dep", "func F() int { return 1 }"),
		"dep/d.go":         "package dep\n\nvar X = F()\n",
		"dep/y.s":          "",
		"dep/x_amd64.syso": "",
	})
	c := linux(false, rule.NoAssembly)
	c.Exceptions = []config.Exception{{Rule: rule.NoCgo, Package: "example.com/dep/...", Reason: "test"}}
	r := run(t, dir, c)
	expect(t, r, "no-assembly example.com/dep y.s:0", "no-binary-object example.com/dep x_amd64.syso:0")
	for _, v := range r.Violations {
		if via := strings.Join(v.Via, " "); via != "example.com/m/mid example.com/dep" {
			t.Errorf("via = %q", via)
		}
	}
}

func TestIgnoreCommentOnCode(t *testing.T) {
	dir := module(t, map[string]string{
		"go.mod":     depMod,
		"a.go":       "package m\n\nimport \"example.com/dep\"\n\n" + ignoreComment + " no-cgo\nvar X = dep.F()\n",
		"dep/go.mod": "module example.com/dep\n",
		"dep/cgo.go": cgoFile("dep", "func F() int { return 1 }"),
		"dep/d.go":   "package dep\n",
	})
	c := linux(false)
	c.Dependencies = false
	expect(t, run(t, dir, c))
}
