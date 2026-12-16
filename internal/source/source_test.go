package source_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/aethiopicuschan/purego-lint/internal/source"
)

func TestIgnoreComments(t *testing.T) {
	for name, tt := range map[string]struct {
		src     string
		ignored []string // imports for which no-unsafe is ignored
	}{
		"single":          {"// ignore-purego-lint-next-line\nimport \"a\"\nimport \"b\"\n", []string{"a"}},
		"group":           {"import (\n\t\"a\"\n\t// ignore-purego-lint-next-line\n\t\"b\"\n\t\"c\"\n)\n", []string{"b"}},
		"no space":        {"//ignore-purego-lint-next-line\nimport \"a\"\n", []string{"a"}},
		"block":           {"/* ignore-purego-lint-next-line */\nimport \"a\"\n", []string{"a"}},
		"blank line":      {"// ignore-purego-lint-next-line\n\n// doc\nimport \"a\"\n", []string{"a"}},
		"trailing":        {"import \"a\" // ignore-purego-lint-next-line\nimport \"b\"\n", []string{"b"}},
		"before group":    {"// ignore-purego-lint-next-line\nimport (\n\t\"a\"\n)\n", nil},
		"rule":            {"// ignore-purego-lint-next-line no-unsafe\nimport \"a\"\n", []string{"a"}},
		"rules":           {"// ignore-purego-lint-next-line no-cgo, no-unsafe -- why\nimport \"a\"\n", []string{"a"}},
		"other rule":      {"// ignore-purego-lint-next-line no-cgo -- no-unsafe\nimport \"a\"\n", nil},
		"only reason":     {"// ignore-purego-lint-next-line -- why\nimport \"a\"\n", []string{"a"}},
		"longer word":     {"// ignore-purego-lint-next-lines\nimport \"a\"\n", nil},
		"in the sentence": {"// use ignore-purego-lint-next-line\nimport \"a\"\n", nil},
		"named import":    {"// ignore-purego-lint-next-line\nimport _ \"a\"\n", []string{"a"}},
		"line directive":  {"//line x.go:100\n// ignore-purego-lint-next-line\nimport \"a\"\n", []string{"a"}},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "x.go")
			if err := os.WriteFile(path, []byte("package x\n\n"+tt.src), 0o644); err != nil {
				t.Fatal(err)
			}
			imports, err := source.Imports(path)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, i := range imports {
				if i.Ignore.Matches("no-unsafe") {
					got = append(got, i.Path)
				}
			}
			if !slices.Equal(got, tt.ignored) {
				t.Errorf("ignored %q, want %q", got, tt.ignored)
			}
		})
	}
}
