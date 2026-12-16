package report

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/aethiopicuschan/purego-lint/pkg/config"
	"github.com/aethiopicuschan/purego-lint/pkg/lint"
	"github.com/aethiopicuschan/purego-lint/pkg/rule"
)

func TestGitHub(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "d.go")
	r := &lint.Result{
		Violations: []lint.Violation{
			{Rule: rule.NoCgo, Package: "m", File: filepath.Join(root, "a,b", "c.go"), Line: 3, Column: 8, Message: "100%", Targets: []string{"t"}},
			{Rule: rule.NoAssembly, Package: "m", File: filepath.Join(root, "a.s"), Message: "asm"},
			{Rule: rule.NoUnsafe, Package: "d", File: outside, Line: 1, Column: 2, Message: "dep", Via: []string{"m", "d"}},
			{Rule: rule.NoCgo, Package: "p", Message: "compile"},
		},
		Errors:           []lint.PackageError{{Package: "e", Target: "t", Message: "x\ny"}},
		UnusedExceptions: []config.Exception{{Rule: rule.NoCgo, Package: "u"}},
	}
	want := []string{
		"::error title=purego-lint%3A no-cgo,file=a%2Cb/c.go,line=3,col=8::" + escapeData(filepath.Join("a,b", "c.go")) + ":3:8: 100%25%0A    targets: t",
		"::error title=purego-lint%3A no-assembly,file=a.s::a.s: asm",
		"::error title=purego-lint%3A no-unsafe::" + escapeData(outside) + ":1:2: dep%0A    via: m -> d",
		"::error title=purego-lint%3A no-cgo::p: compile",
		"::error title=purego-lint::e: x%0Ay [t]",
		"::warning title=purego-lint::unused exception: rule no-cgo, package u",
	}
	var b strings.Builder
	if err := GitHub(&b, root, r); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSuffix(b.String(), "\n"); got != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
}
