package report_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aethiopicuschan/purego-lint/internal/report"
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
		"::error title=purego-lint::e: x%0Ay [t]",
		"::error title=purego-lint%3A no-cgo,file=a%2Cb/c.go,line=3,col=8::" + report.EscapeData(filepath.Join("a,b", "c.go")) + ":3:8: 100%25%0A    targets: t",
		"::error title=purego-lint%3A no-assembly,file=a.s::a.s: asm",
		"::error title=purego-lint%3A no-unsafe::" + report.EscapeData(outside) + ":1:2: dep%0A    via: m -> d",
		"::error title=purego-lint%3A no-cgo::p: compile",
		"::warning title=purego-lint::unused exception: rule no-cgo, package u",
	}
	var b strings.Builder
	if err := report.GitHub(&b, root, r); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSuffix(b.String(), "\n"); got != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
}

func TestGitHubSymlinkedRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Skip(err)
	}
	for _, dirs := range [][2]string{{link, root}, {root, link}} {
		var b strings.Builder
		r := &lint.Result{Violations: []lint.Violation{{File: filepath.Join(dirs[1], "a", "a.go")}}}
		if err := report.GitHub(&b, dirs[0], r); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(b.String(), ",file=a/a.go::") {
			t.Errorf("root %s: %s", dirs[0], &b)
		}
	}
}

func TestGitHubError(t *testing.T) {
	var b strings.Builder
	if err := report.GitHubError(&b, errors.New("a\n::error::b")); err != nil {
		t.Fatal(err)
	}
	if want := "::error title=purego-lint::a%0A::error::b\n"; b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
}
