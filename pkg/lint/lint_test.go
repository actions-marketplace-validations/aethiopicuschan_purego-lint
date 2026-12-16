package lint_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aethiopicuschan/purego-lint/pkg/config"
	"github.com/aethiopicuschan/purego-lint/pkg/lint"
	"github.com/aethiopicuschan/purego-lint/pkg/rule"
)

const mod = "module example.com/m\n\ngo 1.21\n"

// module writes files to a temporary directory and isolates the go command.
func module(t *testing.T, files map[string]string) string {
	t.Helper()
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if files["go.mod"] == "" {
		files["go.mod"] = mod
	}
	for name, data := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// linux returns a configuration for linux/amd64 with extra rules enabled.
func linux(cgo bool, enable ...rule.ID) *config.Config {
	c := config.Default()
	c.Targets = []config.Target{{GOOS: "linux", GOARCH: "amd64", Cgo: cgo}}
	for _, id := range enable {
		c.Rules[id] = true
	}
	return c
}

func run(t *testing.T, dir string, c *config.Config, patterns ...string) *lint.Result {
	t.Helper()
	r, err := lint.Run(t.Context(), lint.Options{Dir: dir, Config: c, Patterns: patterns})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// expect compares violations, written as "rule package file:line".
func expect(t *testing.T, r *lint.Result, want ...string) {
	t.Helper()
	if len(r.Errors) > 0 {
		t.Errorf("unexpected errors: %+v", r.Errors)
	}
	got := []string{}
	for _, v := range r.Violations {
		got = append(got, fmt.Sprintf("%s %s %s:%d", v.Rule, v.Package, filepath.Base(v.File), v.Line))
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("violations:\n got %q\nwant %q", got, want)
	}
}

func TestBuildFallback(t *testing.T) {
	dir := module(t, map[string]string{
		"a/cgo.go":   "package a\n\nimport \"C\"\n\nfunc F() {}\n",
		"a/a.c":      "",
		"a/a.h":      "",
		"a/nocgo.go": "//go:build !cgo\n\npackage a\n\nfunc F() {}\n",
		"a/use.go":   "package a\n\nfunc G() { F() }\n",
	})
	expect(t, run(t, dir, linux(false)))
	expect(t, run(t, dir, linux(true)),
		"no-cgo example.com/m/a cgo.go:3",
		"no-c-source example.com/m/a a.c:0",
		"no-c-source example.com/m/a a.h:0",
	)
}

func TestBuildWithoutFallback(t *testing.T) {
	cgo := "package a\n\nimport \"C\"\n\nfunc F() {}\n"
	t.Run("cgo-only package", func(t *testing.T) {
		expect(t, run(t, module(t, map[string]string{"a/a.go": cgo}), linux(false)),
			"no-cgo example.com/m/a a.go:3")
	})
	t.Run("imported cgo-only package", func(t *testing.T) {
		dir := module(t, map[string]string{
			"a/a.go": cgo,
			"b/b.go": "package b\n\nimport _ \"example.com/m/a\"\n",
		})
		expect(t, run(t, dir, linux(false)), "no-cgo example.com/m/a a.go:3")
		expect(t, run(t, dir, linux(false), "./b"), "no-cgo example.com/m/a a.go:3")
	})
	t.Run("missing symbol", func(t *testing.T) {
		dir := module(t, map[string]string{
			"a/a.go": cgo,
			"a/b.go": "package a\n\nfunc G() { F() }\n",
		})
		r := run(t, dir, linux(false))
		expect(t, r, "no-cgo example.com/m/a a.go:3")
		if !strings.Contains(r.Violations[0].Message, "undefined: F") {
			t.Errorf("message = %q", r.Violations[0].Message)
		}
	})
	t.Run("missing symbol in importer", func(t *testing.T) {
		dir := module(t, map[string]string{
			"a/a.go": cgo,
			"a/b.go": "package a\n",
			"b/b.go": "package b\n\nimport \"example.com/m/a\"\n\nfunc G() { a.F() }\n",
		})
		expect(t, run(t, dir, linux(false)), "no-cgo example.com/m/a a.go:3")
	})
	t.Run("rule disabled", func(t *testing.T) {
		c := linux(false)
		c.Rules[rule.NoCgo] = false
		dir := module(t, map[string]string{"a/a.go": cgo, "b/b.go": "package b\n"})
		expect(t, run(t, dir, c))
	})
}

func TestBuildTargets(t *testing.T) {
	dir := module(t, map[string]string{
		"a/a.go":            "package a\n\nimport _ \"unsafe\"\n",
		"a/a_amd64.s":       "",
		"a/asm.h":           "",
		"a/x_arm64.syso":    "",
		"a/tagged.s":        "//go:build !purego\n",
		"a/ignored_test.go": "package a\n\nimport _ \"unsafe\"\n",
	})
	c := linux(false, rule.NoAssembly, rule.NoUnsafe)
	c.Targets = append(c.Targets,
		config.Target{GOOS: "darwin", GOARCH: "arm64"},
		config.Target{GOOS: "linux", GOARCH: "amd64", Tags: []string{"purego"}},
	)
	r := run(t, dir, c)
	expect(t, r,
		"no-unsafe example.com/m/a a.go:3",
		"no-assembly example.com/m/a a_amd64.s:0",
		"no-assembly example.com/m/a tagged.s:0",
		"no-binary-object example.com/m/a x_arm64.syso:0",
	)
	for _, v := range r.Violations {
		want := map[string]int{"a.go": 3, "a_amd64.s": 2, "tagged.s": 2, "x_arm64.syso": 1}
		if base := filepath.Base(v.File); len(v.Targets) != want[base] {
			t.Errorf("%s: targets = %q", base, v.Targets)
		}
	}
}

func dependency(t *testing.T) string {
	return module(t, map[string]string{
		"go.mod":     mod + "\nrequire example.com/dep v0.0.0\n\nreplace example.com/dep => ./dep\n",
		"main.go":    "package m\n\nimport _ \"example.com/dep/x\"\n",
		"dep/go.mod": "module example.com/dep\n\ngo 1.21\n",
		"dep/x/x.go": "package x\n\nimport _ \"example.com/dep/y\"\n",
		"dep/y/y.go": "package y\n\nimport _ \"unsafe\"\n",
		"dep/y/z.go": "//go:build never\n\npackage y\n\nimport \"C\"\n",
		"dep/z/z.go": "package z\n\nimport \"C\"\n",
	})
}

func TestDependencies(t *testing.T) {
	dir := dependency(t)
	c := linux(false, rule.NoUnsafe)
	r := run(t, dir, c)
	expect(t, r, "no-unsafe example.com/dep/y y.go:3")
	if got := strings.Join(r.Violations[0].Via, " "); got != "example.com/m example.com/dep/x example.com/dep/y" {
		t.Errorf("via = %q", got)
	}

	c.Mode = config.ModeFiles
	expect(t, run(t, dir, c),
		"no-unsafe example.com/dep/y y.go:3",
		"no-cgo example.com/dep/y z.go:5",
	)

	c.Dependencies = false
	expect(t, run(t, dir, c))
	c.Mode = config.ModeBuild
	expect(t, run(t, dir, c))
}

func TestFilesMode(t *testing.T) {
	dir := module(t, map[string]string{
		"a/cgo_windows.go":  "//go:build cgo\n\npackage a\n\nimport \"C\"\n",
		"a/a_test.go":       "package a\n\nimport _ \"unsafe\"\n",
		"a/a.c":             "",
		"a/a.h":             "",
		"asm/asm.go":        "package asm\n",
		"asm/asm_riscv64.s": "",
		"asm/asm.h":         "",
		"testdata/t.go":     "package t\n\nimport \"C\"\n",
		"_x/x.go":           "package x\n\nimport \"C\"\n",
		"nested/go.mod":     "module example.com/nested\n",
		"nested/n.go":       "package n\n\nimport \"C\"\n",
	})
	c := linux(false, rule.NoUnsafe, rule.NoAssembly)
	c.Mode = config.ModeFiles
	expect(t, run(t, filepath.Join(dir, "a"), c),
		"no-cgo example.com/m/a cgo_windows.go:5",
		"no-unsafe example.com/m/a a_test.go:3",
		"no-c-source example.com/m/a a.c:0",
		"no-c-source example.com/m/a a.h:0",
		"no-assembly example.com/m/asm asm_riscv64.s:0",
	)
	if _, err := lint.Run(t.Context(), lint.Options{Dir: dir, Config: c, Patterns: []string{"./a"}}); err == nil {
		t.Error("files mode accepted a pattern")
	}
}

func TestExceptions(t *testing.T) {
	dir := module(t, map[string]string{"a/a.go": "package a\n\nimport _ \"unsafe\"\n"})
	c := linux(false, rule.NoUnsafe)
	c.Exceptions = []config.Exception{
		{Rule: rule.NoUnsafe, Package: "example.com/m/...", Reason: "test"},
		{Rule: rule.NoCgo, Package: "example.com/m/a", Reason: "test"},
	}
	r := run(t, dir, c)
	expect(t, r)
	if len(r.UnusedExceptions) != 1 || r.UnusedExceptions[0].Rule != rule.NoCgo {
		t.Errorf("unused exceptions = %+v", r.UnusedExceptions)
	}
}

func TestIncompleteInspection(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"missing dependency": {"a.go": "package m\n\nimport _ \"example.com/missing\"\n"},
		"syntax error":       {"a.go": "package m\n\nimport (\n"},
		"no packages":        {"a_windows.go": "package m\n"},
	} {
		t.Run(name, func(t *testing.T) {
			if r := run(t, module(t, files), linux(false)); len(r.Errors) == 0 {
				t.Error("expected an error")
			}
		})
	}
	t.Run("unknown target", func(t *testing.T) {
		c := linux(false)
		c.Targets[0].GOOS = "linx"
		_, err := lint.Run(t.Context(), lint.Options{Dir: module(t, map[string]string{"a.go": "package m\n"}), Config: c})
		if err == nil || !strings.Contains(err.Error(), "unsupported target linx/amd64") {
			t.Errorf("err = %v", err)
		}
	})
}
