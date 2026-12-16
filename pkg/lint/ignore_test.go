package lint_test

import (
	"strings"
	"testing"

	"github.com/aethiopicuschan/purego-lint/pkg/config"
	"github.com/aethiopicuschan/purego-lint/pkg/rule"
)

const ignoreComment = "// ignore-purego-lint-next-line"

func TestIgnoreComment(t *testing.T) {
	dir := module(t, map[string]string{
		"go.mod":     depMod,
		"a/a.go":     "package a\n\n" + ignoreComment + "\nimport _ \"unsafe\"\n",
		"a/b.go":     "package a\n\n" + ignoreComment + " no-cgo\nimport _ \"unsafe\"\n",
		"a/c.go":     "package a\n\nimport _ \"example.com/dep\"\n",
		"dep/go.mod": "module example.com/dep\n",
		"dep/d.go":   "package dep\n\n" + ignoreComment + "\nimport _ \"unsafe\"\n",
	})
	for _, mode := range []config.Mode{config.ModeBuild, config.ModeFiles} {
		c := linux(false, rule.NoUnsafe)
		c.Mode = mode
		expect(t, run(t, dir, c),
			"no-unsafe example.com/m/a b.go:4",
			"no-unsafe example.com/dep d.go:4")
	}
}

func TestIgnoreCommentCgo(t *testing.T) {
	cgo := "package a\n\n" + ignoreComment + " no-cgo\n\n// #include <stdio.h>\nimport \"C\"\n\nimport _ \"unsafe\"\n\nfunc F() {}\n"
	t.Run("cgo-only package", func(t *testing.T) {
		dir := module(t, map[string]string{"a/a.go": cgo})
		expect(t, run(t, dir, linux(false)))
		expect(t, run(t, dir, linux(true)))
		expect(t, run(t, dir, files(linux(false))))
		// The comment does not cover other rules.
		expect(t, run(t, dir, linux(false, rule.NoUnsafe)), "no-unsafe example.com/m/a a.go:8")
	})
	t.Run("missing symbol", func(t *testing.T) {
		dir := module(t, map[string]string{"a/a.go": cgo, "a/b.go": "package a\n\nfunc G() { F() }\n"})
		expect(t, run(t, dir, linux(false)))
	})
	t.Run("runtime/cgo", func(t *testing.T) {
		dir := module(t, map[string]string{"a.go": "package m\n\n" + ignoreComment + "\nimport _ \"runtime/cgo\"\n"})
		expect(t, run(t, dir, linux(false)))
	})
	t.Run("dependency", func(t *testing.T) {
		dir := module(t, map[string]string{
			"go.mod":     depMod,
			"m.go":       "package m\n\nimport _ \"example.com/dep\"\n",
			"dep/go.mod": "module example.com/dep\n",
			"dep/a.go":   cgo,
		})
		expect(t, run(t, dir, linux(false)), "no-cgo example.com/dep a.go:6")
	})
}

func TestIgnoreCommentUnknownRule(t *testing.T) {
	dir := module(t, map[string]string{"a.go": "package m\n\n" + ignoreComment + " no-unsfe\nimport _ \"unsafe\"\n"})
	r := run(t, dir, linux(false, rule.NoUnsafe))
	if len(r.Violations) != 1 || len(r.Errors) != 1 || !strings.Contains(r.Errors[0].Message, `unknown rule "no-unsfe"`) {
		t.Errorf("violations = %+v, errors = %+v", r.Violations, r.Errors)
	}
}
