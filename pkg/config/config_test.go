package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aethiopicuschan/purego-lint/pkg/config"
	"github.com/aethiopicuschan/purego-lint/pkg/rule"
)

func TestParse(t *testing.T) {
	c, err := config.Parse(strings.NewReader(`
version: 1
mode: files
dependencies: false
targets:
  - { goos: linux, goarch: amd64, tags: [purego] }
rules:
  no-unsafe: true
  no-cgo: false
exceptions:
  - { rule: no-unsafe, package: example.com/a/..., reason: needed }
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Mode != config.ModeFiles || c.Dependencies || len(c.Targets) != 1 || c.Targets[0].Cgo {
		t.Errorf("unexpected config: %+v", c)
	}
	for id, want := range map[rule.ID]bool{
		rule.NoUnsafe: true, rule.NoCgo: false, rule.NoCSource: true, rule.NoAssembly: false,
	} {
		if got := c.Enabled(id); got != want {
			t.Errorf("Enabled(%s) = %v, want %v", id, got, want)
		}
	}
}

func TestParseDefaults(t *testing.T) {
	c, err := config.Parse(strings.NewReader("version: 1\nmode:\ndependencies:\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Mode != config.ModeBuild || !c.Dependencies || !c.Enabled(rule.NoCgo) {
		t.Errorf("unexpected defaults: %+v", c)
	}
}

func TestParseErrors(t *testing.T) {
	for name, tt := range map[string]struct{ in, want string }{
		"empty":             {"", "version must be 1"},
		"version":           {"version: 2", "version must be 1"},
		"unknown key":       {"version: 1\nrule: {}", "field rule not found"},
		"unknown rule":      {"version: 1\nrules: {no-cg: true}", `unknown rule "no-cg"`},
		"null rule":         {"version: 1\nrules: {no-cgo: }", "must be true or false"},
		"all rules off":     {"version: 1\nrules: {no-cgo: false, no-c-source: false, no-binary-object: false}", "at least one rule"},
		"mode":              {"version: 1\nmode: all", "mode must be"},
		"target":            {"version: 1\ntargets: [{goos: linux}]", "goos and goarch are required"},
		"tag":               {"version: 1\ntargets: [{goos: linux, goarch: arm64, tags: ['a,b']}]", "invalid build tag"},
		"negated tag":       {"version: 1\ntargets: [{goos: linux, goarch: arm64, tags: ['!purego']}]", "invalid build tag"},
		"relative package":  {"version: 1\nexceptions: [{rule: no-cgo, package: ./a, reason: r}]", "must be an import path"},
		"exception rule":    {"version: 1\nexceptions: [{rule: x, package: a, reason: r}]", `unknown rule "x"`},
		"exception reason":  {"version: 1\nexceptions: [{rule: no-cgo, package: a}]", "reason is required"},
		"exception package": {"version: 1\nexceptions: [{rule: no-cgo, package: a/.../b, reason: r}]", "must be an import path"},
		"exclude key":       {"version: 1\nexclude: {file: [a]}", "field file not found"},
		"exclude package":   {"version: 1\nexclude: {packages: [./a]}", "exclude.packages[0]"},
		"exclude parent":    {"version: 1\nexclude: {files: [../a.go]}", "exclude.files[0]"},
		"exclude absolute":  {"version: 1\nexclude: {files: [/a.go]}", "exclude.files[0]"},
		"exclude directory": {"version: 1\nexclude: {files: [a/]}", "exclude.files[0]"},
		"exclude syntax":    {"version: 1\nexclude: {files: ['a/[.go']}", "exclude.files[0]"},
		"all null":          {"version: 1\nrules: {all: }", "must be true or false"},
		"all in exception":  {"version: 1\nexceptions: [{rule: all, package: a, reason: r}]", `unknown rule "all"`},
		"two documents":     {"version: 1\n---\nversion: 1", "only one YAML document"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := config.Parse(strings.NewReader(tt.in))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got error %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestExceptionMatches(t *testing.T) {
	for _, tt := range []struct {
		pattern, pkg string
		want         bool
	}{
		{"example.com/a", "example.com/a", true},
		{"example.com/a", "example.com/a/b", false},
		{"example.com/a/...", "example.com/a", true},
		{"example.com/a/...", "example.com/a/b/c", true},
		{"example.com/a/...", "example.com/ab", false},
	} {
		e := config.Exception{Rule: rule.NoCgo, Package: tt.pattern}
		if got := e.Matches(rule.NoCgo, tt.pkg); got != tt.want {
			t.Errorf("%q matches %q = %v, want %v", tt.pattern, tt.pkg, got, tt.want)
		}
		if e.Matches(rule.NoUnsafe, tt.pkg) {
			t.Errorf("%q matched another rule", tt.pattern)
		}
	}
}

func TestFind(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "mod", "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(path string) {
		t.Helper()
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, config.FileName))
	write(filepath.Join(root, "mod", "go.mod"))
	if got, err := config.Find(sub); err != nil || got != "" {
		t.Errorf("Find crossed the module root: %q, %v", got, err)
	}
	want := filepath.Join(root, "mod", config.FileName)
	write(want)
	if got, err := config.Find(sub); err != nil || got != want {
		t.Errorf("Find = %q, %v, want %q", got, err, want)
	}
}

func TestExcludeMatchesFile(t *testing.T) {
	for _, tt := range []struct {
		pattern, name string
		want          bool
	}{
		{"a.go", "a.go", true},
		{"a.go", "x/a.go", false},
		{"*.go", "x/a.go", false},
		{"x/*.go", "x/a.go", true},
		{"x", "x/a.go", false},
		{"x/**", "x/a.go", true},
		{"x/**", "x/y/a.go", true},
		{"x/**", "xy/a.go", false},
		{"**/a.go", "a.go", true},
		{"**/a.go", "x/y/a.go", true},
		{"**/a.go", "x/ba.go", false},
		{"x/**/a.go", "x/a.go", true},
		{"x/**/**/a.go", "x/y/z/a.go", true},
		{"x/**/y/*.go", "x/1/y/2/y/a.go", true},
		{"**", "x/a.go", true},
	} {
		if got := (config.Exclude{Files: []string{tt.pattern}}).MatchesFile(tt.name); got != tt.want {
			t.Errorf("%q matches %q = %v, want %v", tt.pattern, tt.name, got, tt.want)
		}
	}
}

func TestAllRules(t *testing.T) {
	byDefault := func(r rule.Info) bool { return r.Default }
	always := func(rule.Info) bool { return true }
	for in, want := range map[string]func(rule.Info) bool{
		"{all: true}":                                   always,
		"{all: true, no-unsafe: false}":                 always,
		"{no-cgo: false, no-assembly: true, all: true}": always,
		"{all: false}":                                  byDefault,
	} {
		c, err := config.Parse(strings.NewReader("version: 1\nrules: " + in))
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		for _, r := range rule.All() {
			if got := c.Enabled(r.ID); got != want(r) {
				t.Errorf("%s: Enabled(%s) = %v", in, r.ID, got)
			}
		}
	}
}
