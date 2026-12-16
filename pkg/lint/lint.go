// Package lint checks that Go packages satisfy a configurable definition of
// "pure Go".
package lint

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/aethiopicuschan/purego-lint/internal/golist"
	"github.com/aethiopicuschan/purego-lint/internal/paths"
	"github.com/aethiopicuschan/purego-lint/pkg/config"
	"github.com/aethiopicuschan/purego-lint/pkg/rule"
)

// Options configures Run.
type Options struct {
	// Dir is the directory to run in. It defaults to the current directory.
	Dir string
	// Patterns are go command package patterns. They default to "./...".
	// Files mode always covers the whole module and accepts no other pattern.
	Patterns []string
	// Config defaults to config.Default().
	Config *config.Config
}

// Violation is a breach of a rule.
type Violation struct {
	Rule    rule.ID `json:"rule"`
	Package string  `json:"package"`
	// File is an absolute path, or "" when no single file is responsible.
	File string `json:"file,omitempty"`
	// Line and Column are 1-based, or 0 when the whole file is responsible.
	Line    int    `json:"line,omitempty"`
	Column  int    `json:"column,omitempty"`
	Message string `json:"message"`
	// Targets lists the affected build targets. It is empty in files mode.
	Targets []string `json:"targets,omitempty"`
	// Via is the import chain from an inspected package to a dependency.
	Via []string `json:"via,omitempty"`
}

// PackageError reports a package that could not be fully inspected.
type PackageError struct {
	Package string `json:"package"`
	Target  string `json:"target,omitempty"`
	Message string `json:"message"`
}

// Result is the outcome of a run. A run proves the absence of violations only
// when both Violations and Errors are empty.
type Result struct {
	Violations []Violation    `json:"violations"`
	Errors     []PackageError `json:"errors"`
	// UnusedExceptions lists exceptions that did not suppress anything.
	UnusedExceptions []config.Exception `json:"unusedExceptions"`
}

// Run lints packages. The returned error is reserved for problems that prevent
// the run as a whole; see Result.Errors for problems with single packages.
func Run(ctx context.Context, opts Options) (*Result, error) {
	cfg := opts.Config
	if cfg == nil {
		cfg = config.Default()
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}
	dir, err := filepath.Abs(opts.Dir)
	if err != nil {
		return nil, err
	}
	patterns := opts.Patterns
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	targets, err := resolveTargets(ctx, dir, cfg.Targets)
	if err != nil {
		return nil, err
	}

	l := &linter{
		cfg:        cfg,
		dir:        dir,
		patterns:   patterns,
		violations: map[violationKey]*Violation{},
		used:       make([]bool, len(cfg.Exceptions)),
	}
	if len(cfg.Exclude.Files) > 0 {
		if l.root, err = golist.Root(ctx, dir); err != nil {
			return nil, fmt.Errorf("finding the module root for exclude.files: %w", err)
		}
	}
	if cfg.Mode == config.ModeFiles {
		err = l.runFiles(ctx, targets)
	} else {
		for _, t := range targets {
			if err = l.runBuild(ctx, t); err != nil {
				err = fmt.Errorf("%s: %w", t, err)
				break
			}
		}
	}
	if err != nil {
		return nil, err
	}
	return l.result(), nil
}

func resolveTargets(ctx context.Context, dir string, targets []config.Target) ([]config.Target, error) {
	if len(targets) == 0 {
		goos, goarch, err := golist.Host(ctx, dir)
		if err != nil {
			return nil, err
		}
		return []config.Target{{GOOS: goos, GOARCH: goarch}}, nil
	}
	// go list accepts unknown platforms and would silently select few files.
	platforms, err := golist.Platforms(ctx, dir)
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, t := range targets {
		if p := t.GOOS + "/" + t.GOARCH; !platforms[p] {
			errs = append(errs, fmt.Errorf("unsupported target %s", p))
		}
	}
	return targets, errors.Join(errs...)
}

type violationKey struct {
	rule         rule.ID
	pkg, file    string
	line, column int
	message, via string
}

type linter struct {
	cfg        *config.Config
	dir        string
	root       string // module or workspace root, only set if files are excluded
	patterns   []string
	violations map[violationKey]*Violation
	errors     []PackageError
	used       []bool
}

// excepted reports whether an exception applies, and marks it as used.
func (l *linter) excepted(id rule.ID, pkg string) bool {
	excepted := false
	for i, e := range l.cfg.Exceptions {
		if e.Matches(id, pkg) {
			l.used[i] = true
			excepted = true
		}
	}
	return excepted
}

// add records a violation unless its rule is disabled or an exception applies.
func (l *linter) add(v Violation, target string) {
	if !l.cfg.Enabled(v.Rule) {
		return
	}
	if l.excepted(v.Rule, v.Package) {
		return
	}
	key := violationKey{v.Rule, v.Package, v.File, v.Line, v.Column, v.Message, strings.Join(v.Via, " ")}
	known, ok := l.violations[key]
	if !ok {
		known = &v
		l.violations[key] = known
	}
	if target != "" && !slices.Contains(known.Targets, target) {
		known.Targets = append(known.Targets, target)
	}
}

// excludesFile reports whether the configuration excludes a file, given as an
// absolute path.
func (l *linter) excludesFile(file string) bool {
	if l.root == "" {
		return false
	}
	rel, ok := paths.Below(l.root, file)
	return ok && l.cfg.Exclude.MatchesFile(filepath.ToSlash(rel))
}

func (l *linter) addError(pkg, target, message string) {
	e := PackageError{Package: pkg, Target: target, Message: strings.TrimSpace(message)}
	if !slices.Contains(l.errors, e) {
		l.errors = append(l.errors, e)
	}
}

func (l *linter) result() *Result {
	// Non-nil slices keep the JSON form free of nulls.
	r := &Result{
		Violations:       []Violation{},
		Errors:           append([]PackageError{}, l.errors...),
		UnusedExceptions: []config.Exception{},
	}
	for _, v := range l.violations {
		r.Violations = append(r.Violations, *v)
	}
	slices.SortFunc(r.Violations, func(a, b Violation) int {
		return cmp.Or(
			cmp.Compare(a.Package, b.Package),
			cmp.Compare(a.File, b.File),
			cmp.Compare(a.Line, b.Line),
			cmp.Compare(a.Column, b.Column),
			cmp.Compare(a.Rule, b.Rule),
			cmp.Compare(a.Message, b.Message),
		)
	})
	for i, e := range l.cfg.Exceptions {
		if !l.used[i] {
			r.UnusedExceptions = append(r.UnusedExceptions, e)
		}
	}
	return r
}
