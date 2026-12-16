// Package config defines, loads and validates purego-lint configuration.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/aethiopicuschan/purego-lint/pkg/rule"
)

const (
	// FileName is the name of the configuration file searched for by Find.
	FileName = ".purego.yaml"
	// Version is the supported configuration version.
	Version = 1
	// AllRules is a key for Config.Rules that, when true, enables every rule
	// regardless of the other entries.
	AllRules rule.ID = "all"
)

// Mode selects which files are inspected.
type Mode string

const (
	// ModeBuild inspects the files selected by the go command for each target.
	ModeBuild Mode = "build"
	// ModeFiles inspects every file, ignoring build constraints.
	ModeFiles Mode = "files"
)

// Target is a build configuration.
type Target struct {
	GOOS   string   `yaml:"goos" json:"goos"`
	GOARCH string   `yaml:"goarch" json:"goarch"`
	Cgo    bool     `yaml:"cgo" json:"cgo"`
	Tags   []string `yaml:"tags" json:"tags,omitempty"`
}

// String returns a compact representation such as "linux/amd64,cgo=off".
func (t Target) String() string {
	cgo := "off"
	if t.Cgo {
		cgo = "on"
	}
	s := fmt.Sprintf("%s/%s,cgo=%s", t.GOOS, t.GOARCH, cgo)
	if len(t.Tags) > 0 {
		s += ",tags=" + strings.Join(t.Tags, "+")
	}
	return s
}

// Exception suppresses the violations of one rule in matching packages.
type Exception struct {
	Rule rule.ID `yaml:"rule" json:"rule"`
	// Package is an import path. A trailing "/..." also matches subpackages.
	Package string `yaml:"package" json:"package"`
	Reason  string `yaml:"reason" json:"reason"`
}

// Matches reports whether the exception applies to the rule and package.
func (e Exception) Matches(id rule.ID, importPath string) bool {
	return e.Rule == id && matchPackage(e.Package, importPath)
}

func matchPackage(pattern, importPath string) bool {
	if prefix, ok := strings.CutSuffix(pattern, "/..."); ok {
		return importPath == prefix || strings.HasPrefix(importPath, prefix+"/")
	}
	return importPath == pattern
}

// Exclude selects code that is not inspected at all.
type Exclude struct {
	// Packages lists import paths. A trailing "/..." also matches subpackages.
	Packages []string `yaml:"packages" json:"packages,omitempty"`
	// Files lists slash-separated patterns relative to the root of the main
	// module. Each element uses the syntax of path.Match, and "**" matches any
	// number of directories.
	Files []string `yaml:"files" json:"files,omitempty"`
}

// MatchesPackage reports whether the package is excluded.
func (e Exclude) MatchesPackage(importPath string) bool {
	return slices.ContainsFunc(e.Packages, func(p string) bool { return matchPackage(p, importPath) })
}

// MatchesFile reports whether the file is excluded. The name is
// slash-separated and relative to the root of the main module.
func (e Exclude) MatchesFile(name string) bool {
	elems := strings.Split(name, "/")
	return slices.ContainsFunc(e.Files, func(p string) bool {
		return matchElems(strings.Split(p, "/"), elems)
	})
}

func matchElems(pattern, name []string) bool {
	for len(pattern) > 0 {
		if pattern[0] == "**" {
			for len(pattern) > 1 && pattern[1] == "**" {
				pattern = pattern[1:]
			}
			if len(pattern) == 1 {
				return len(name) > 0
			}
			for i := range name {
				if matchElems(pattern[1:], name[i:]) {
					return true
				}
			}
			return false
		}
		if len(name) == 0 {
			return false
		}
		if ok, err := path.Match(pattern[0], name[0]); !ok || err != nil {
			return false
		}
		pattern, name = pattern[1:], name[1:]
	}
	return len(name) == 0
}

// Config controls a lint run. Use Default as the starting point when building
// one in code, because the zero value is not valid.
type Config struct {
	Version int
	Mode    Mode
	// Targets lists the build configurations to inspect. When empty, the
	// go command's current GOOS and GOARCH are used with cgo disabled.
	Targets []Target
	// Dependencies includes packages from other modules. The standard library
	// is never inspected.
	Dependencies bool
	// Rules overrides the default state of individual rules. If AllRules is
	// true, every rule is enabled and the other entries have no effect.
	Rules      map[rule.ID]bool
	Exceptions []Exception
	Exclude    Exclude
}

// Default returns the configuration used when no file is present.
func Default() *Config {
	return &Config{
		Version:      Version,
		Mode:         ModeBuild,
		Dependencies: true,
		Rules:        map[rule.ID]bool{},
	}
}

// Enabled reports whether a rule is active.
func (c *Config) Enabled(id rule.ID) bool {
	if c.Rules[AllRules] {
		return true
	}
	if enabled, ok := c.Rules[id]; ok {
		return enabled
	}
	info, _ := rule.Lookup(id)
	return info.Default
}

// Validate reports every problem found in the configuration.
func (c *Config) Validate() error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if c.Version != Version {
		add("version must be %d, got %d", Version, c.Version)
	}
	if c.Mode != ModeBuild && c.Mode != ModeFiles {
		add("mode must be %q or %q, got %q", ModeBuild, ModeFiles, c.Mode)
	}
	for i, t := range c.Targets {
		if t.GOOS == "" || t.GOARCH == "" {
			add("targets[%d]: goos and goarch are required", i)
		}
		for _, tag := range t.Tags {
			if !validTag(tag) {
				add("targets[%d]: invalid build tag %q", i, tag)
			}
		}
	}
	enabled := false
	for _, r := range rule.All() {
		enabled = enabled || c.Enabled(r.ID)
	}
	if !enabled {
		add("at least one rule must be enabled")
	}
	for id := range c.Rules {
		if _, ok := rule.Lookup(id); !ok && id != AllRules {
			add("rules: unknown rule %q (known rules: %s, %s)", id, AllRules, knownRules())
		}
	}
	for i, e := range c.Exceptions {
		if _, ok := rule.Lookup(e.Rule); !ok {
			add("exceptions[%d]: unknown rule %q (known rules: %s)", i, e.Rule, knownRules())
		}
		if !validPackage(strings.TrimSuffix(e.Package, "/...")) {
			add("exceptions[%d]: package must be an import path, optionally ending in \"/...\", got %q", i, e.Package)
		}
		if strings.TrimSpace(e.Reason) == "" {
			add("exceptions[%d]: reason is required", i)
		}
	}
	for i, p := range c.Exclude.Packages {
		if !validPackage(strings.TrimSuffix(p, "/...")) {
			add("exclude.packages[%d]: must be an import path, optionally ending in \"/...\", got %q", i, p)
		}
	}
	for i, p := range c.Exclude.Files {
		if !validFilePattern(p) {
			add("exclude.files[%d]: must be a valid pattern relative to the module root, got %q", i, p)
		}
	}
	return errors.Join(errs...)
}

func validFilePattern(p string) bool {
	if p == "" || p == "." || p != path.Clean(p) || p[0] == '/' || p == ".." || strings.HasPrefix(p, "../") {
		return false
	}
	return !slices.ContainsFunc(strings.Split(p, "/"), func(elem string) bool {
		_, err := path.Match(elem, "")
		return err != nil
	})
}

func validTag(tag string) bool {
	return tag != "" && !strings.ContainsFunc(tag, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '.'
	})
}

func validPackage(p string) bool {
	return p != "" && p == path.Clean(p) && p[0] != '.' && p[0] != '/' &&
		!strings.Contains(p, "...") && !strings.ContainsFunc(p, unicode.IsSpace)
}

func knownRules() string {
	var ids []string
	for _, r := range rule.All() {
		ids = append(ids, string(r.ID))
	}
	return strings.Join(ids, ", ")
}

// file mirrors Config with pointers, so that explicit nulls and omitted keys
// cannot silently turn a setting off.
type file struct {
	Version      int               `yaml:"version"`
	Mode         *Mode             `yaml:"mode"`
	Targets      []Target          `yaml:"targets"`
	Dependencies *bool             `yaml:"dependencies"`
	Rules        map[rule.ID]*bool `yaml:"rules"`
	Exceptions   []Exception       `yaml:"exceptions"`
	Exclude      Exclude           `yaml:"exclude"`
}

// Parse reads and validates a YAML configuration. Unknown keys are errors.
func Parse(r io.Reader) (*Config, error) {
	dec := yaml.NewDecoder(r)
	dec.KnownFields(true)
	var f file
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err == nil {
		return nil, errors.New("only one YAML document is allowed")
	} else if !errors.Is(err, io.EOF) {
		return nil, err
	}

	c := Default()
	c.Version = f.Version
	c.Targets = f.Targets
	c.Exceptions = f.Exceptions
	c.Exclude = f.Exclude
	if f.Mode != nil {
		c.Mode = *f.Mode
	}
	if f.Dependencies != nil {
		c.Dependencies = *f.Dependencies
	}
	for id, enabled := range f.Rules {
		if enabled == nil {
			return nil, fmt.Errorf("rules: %q must be true or false", id)
		}
		c.Rules[id] = *enabled
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// Load parses the configuration file at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := Parse(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Find looks for FileName in dir and its parents, stopping at the first
// directory that contains a go.mod file. It returns "" when there is none.
func Find(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for {
		path := filepath.Join(dir, FileName)
		if _, err := os.Stat(path); err == nil {
			return path, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return "", nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil
		}
		dir = parent
	}
}
