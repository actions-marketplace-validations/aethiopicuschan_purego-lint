package lint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aethiopicuschan/purego-lint/pkg/config"
	"github.com/aethiopicuschan/purego-lint/pkg/rule"
)

const depMod = mod + "\nrequire example.com/dep v0.0.0\n\nreplace example.com/dep => ./dep\n"

func files(c *config.Config) *config.Config {
	c.Mode = config.ModeFiles
	return c
}

func TestFilesModeSymlinkedRoot(t *testing.T) {
	dir := module(t, map[string]string{"a/a.go": "package a\n\nimport \"C\"\n"})
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	for _, d := range []string{link, filepath.Join(link, "a")} {
		t.Setenv("PWD", d)
		expect(t, run(t, d, files(linux(false))), "no-cgo example.com/m/a a.go:3")
	}
}

func TestFilesModeImportedTestdata(t *testing.T) {
	dir := module(t, map[string]string{
		"a.go":            "package m\n\nimport _ \"example.com/m/testdata/x\"\n",
		"testdata/x/x.go": "package x\n\nimport _ \"unsafe\"\n",
	})
	c := files(linux(false, rule.NoUnsafe))
	c.Dependencies = false
	expect(t, run(t, dir, c), "no-unsafe example.com/m/testdata/x x.go:3")
}

func TestFilesModeTestOnlyDependency(t *testing.T) {
	dir := module(t, map[string]string{
		"go.mod":     depMod,
		"a.go":       "package m\n",
		"a_test.go":  "package m_test\n\nimport _ \"example.com/dep\"\n",
		"dep/go.mod": "module example.com/dep\n",
		"dep/d.go":   "package dep\n\nimport \"C\"\n",
	})
	r := run(t, dir, files(linux(false)))
	expect(t, r, "no-cgo example.com/dep d.go:3")
	if got := strings.Join(r.Violations[0].Via, " "); got != "example.com/m example.com/dep" {
		t.Errorf("via = %q", got)
	}
}

func TestFilesModeIgnoreDirective(t *testing.T) {
	dir := module(t, map[string]string{
		"go.mod":       "module example.com/m\n\ngo 1.25\n\nignore ./root\n\nignore any\n",
		"a.go":         "package m\n",
		"root/x.c":     "",
		"any/x.c":      "",
		"sub/any/x.c":  "",
		"sub/root/x.c": "",
	})
	expect(t, run(t, dir, files(linux(false))), "no-c-source example.com/m/sub/root x.c:0")
}

func TestCgoTaggedFiles(t *testing.T) {
	tagged := "//go:build cgo\n\npackage a\n\nfunc F() {}\n"
	t.Run("missing symbol", func(t *testing.T) {
		dir := module(t, map[string]string{"a/a.go": tagged, "a/b.go": "package a\n\nfunc G() { F() }\n"})
		expect(t, run(t, dir, linux(false)), "no-cgo example.com/m/a a.go:0")
	})
	t.Run("whole package", func(t *testing.T) {
		dir := module(t, map[string]string{"a/a.go": tagged, "b/b.go": "package b\n"})
		expect(t, run(t, dir, linux(false)), "no-cgo example.com/m/a a.go:0")
	})
	t.Run("imported package", func(t *testing.T) {
		dir := module(t, map[string]string{"a/a.go": tagged, "b/b.go": "package b\n\nimport _ \"example.com/m/a\"\n"})
		expect(t, run(t, dir, linux(false)), "no-cgo example.com/m/a a.go:0")
	})
}

func TestRuntimeCgo(t *testing.T) {
	dir := module(t, map[string]string{"a.go": "package m\n\nimport _ \"runtime/cgo\"\n"})
	expect(t, run(t, dir, linux(false)), "no-cgo example.com/m a.go:3")
}

func TestSwig(t *testing.T) {
	dir := module(t, map[string]string{"a.go": "package m\n\nfunc G() { Hello() }\n", "x.swig": "%module m\n"})
	expect(t, run(t, dir, linux(false)), "no-cgo example.com/m x.swig:0")
}

func TestUnrelatedCompileError(t *testing.T) {
	dir := module(t, map[string]string{
		"a/cgo.go":   "package a\n\nimport \"C\"\n\nfunc F() {}\n",
		"a/nocgo.go": "//go:build !cgo\n\npackage a\n\nfunc F() {}\n",
		"b/b.go":     "package b\n\nimport \"example.com/m/a\"\n\nfunc G() int { a.F(); return \"\" }\n",
	})
	c := linux(false)
	c.Exceptions = []config.Exception{{Rule: rule.NoCgo, Package: "example.com/m/b", Reason: "test"}}
	r := run(t, dir, c)
	if len(r.Violations) != 0 || len(r.Errors) != 1 || r.Errors[0].Package != "example.com/m/b" {
		t.Errorf("violations = %+v, errors = %+v", r.Violations, r.Errors)
	}
}

func TestExceptedCgoPackageIsStillInspected(t *testing.T) {
	dir := module(t, map[string]string{
		"go.mod":     depMod,
		"main.go":    "package m\n\nimport _ \"example.com/m/a\"\n",
		"a/a.go":     "package a\n\nimport \"C\"\n\nimport _ \"example.com/dep\"\n",
		"dep/go.mod": "module example.com/dep\n",
		"dep/d.go":   "package dep\n\nimport _ \"unsafe\"\n",
	})
	c := linux(false, rule.NoUnsafe)
	c.Exceptions = []config.Exception{{Rule: rule.NoCgo, Package: "example.com/m/a", Reason: "test"}}
	expect(t, run(t, dir, c), "no-unsafe example.com/dep d.go:3")
}

func TestUnmatchedPattern(t *testing.T) {
	dir := module(t, map[string]string{"a.go": "package m\n", "sub/x.txt": "", "c/c.go": "package c\n\nimport \"C\"\n"})
	r := run(t, dir, linux(false), ".", "./sub/...")
	if len(r.Errors) != 1 || !strings.Contains(r.Errors[0].Message, "matched no packages") {
		t.Errorf("errors = %+v", r.Errors)
	}
	expect(t, run(t, dir, linux(false), ".", "./c/..."), "no-cgo example.com/m/c c.go:3")
}

func TestTagsFromEnvironmentAreIgnored(t *testing.T) {
	dir := module(t, map[string]string{
		"a.go": "//go:build !purego\n\npackage m\n\nimport _ \"unsafe\"\n",
		"b.go": "package m\n",
	})
	t.Setenv("GOFLAGS", "-tags=purego")
	expect(t, run(t, dir, linux(false, rule.NoUnsafe)), "no-unsafe example.com/m a.go:5")
}

func TestWorkspaceModulesAreDependencies(t *testing.T) {
	dir := module(t, map[string]string{
		"go.work":  "go 1.21\n\nuse ./a\nuse ./b\n",
		"a/go.mod": "module example.com/a\n\ngo 1.21\n",
		"a/a.go":   "package a\n\nimport _ \"example.com/b\"\n",
		"b/go.mod": "module example.com/b\n\ngo 1.21\n",
		"b/b.go":   "package b\n\nimport _ \"unsafe\"\n",
	})
	t.Setenv("GOWORK", "")
	for _, mode := range []config.Mode{config.ModeBuild, config.ModeFiles} {
		c := linux(false, rule.NoUnsafe)
		c.Mode = mode
		expect(t, run(t, filepath.Join(dir, "a"), c), "no-unsafe example.com/b b.go:3")
		c.Dependencies = false
		expect(t, run(t, filepath.Join(dir, "a"), c))
	}
}

func TestViaPerTarget(t *testing.T) {
	dir := module(t, map[string]string{
		"a_linux.go":   "package m\n\nimport _ \"example.com/m/x\"\n",
		"a_windows.go": "package m\n\nimport _ \"example.com/m/y\"\n",
		"x/x.go":       "package x\n\nimport _ \"example.com/m/z\"\n",
		"y/y.go":       "package y\n\nimport _ \"example.com/m/z\"\n",
		"z/z.go":       "package z\n\nimport _ \"unsafe\"\n",
	})
	c := linux(false, rule.NoUnsafe)
	c.Targets = append(c.Targets, config.Target{GOOS: "windows", GOARCH: "amd64"})
	r := run(t, dir, c, ".")
	if len(r.Violations) != 2 {
		t.Fatalf("violations = %+v", r.Violations)
	}
	for _, v := range r.Violations {
		want := map[string]string{"example.com/m/x": "linux/amd64,cgo=off", "example.com/m/y": "windows/amd64,cgo=off"}[v.Via[1]]
		if len(v.Targets) != 1 || v.Targets[0] != want {
			t.Errorf("via %q has targets %q", v.Via, v.Targets)
		}
	}
}
