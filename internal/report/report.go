// Package report renders lint results.
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/aethiopicuschan/purego-lint/pkg/config"
	"github.com/aethiopicuschan/purego-lint/pkg/lint"
)

// JSON writes the whole result as a JSON object.
func JSON(w io.Writer, r *lint.Result) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// Text writes violations to out, and errors and warnings to diag. Paths below
// dir are shortened.
func Text(out, diag io.Writer, dir string, r *lint.Result) error {
	var b strings.Builder
	for _, v := range r.Violations {
		fmt.Fprintf(&b, "%s: %s (%s)%s\n", location(dir, v), v.Message, v.Rule, details(v))
	}
	if _, err := io.WriteString(out, b.String()); err != nil {
		return err
	}

	b.Reset()
	for _, e := range r.Errors {
		fmt.Fprintf(&b, "error: %s\n", errorText(e))
	}
	for _, e := range r.UnusedExceptions {
		fmt.Fprintf(&b, "warning: %s\n", unusedText(e))
	}
	_, err := io.WriteString(diag, b.String())
	return err
}

// location returns the position of a violation, or its package if unknown.
func location(dir string, v lint.Violation) string {
	if v.File == "" {
		return v.Package
	}
	file := shorten(dir, v.File)
	if v.Line > 0 {
		return fmt.Sprintf("%s:%d:%d", file, v.Line, v.Column)
	}
	return file
}

// details returns the indented lines shown below a violation.
func details(v lint.Violation) string {
	var s string
	if len(v.Targets) > 0 {
		s += "\n    targets: " + strings.Join(v.Targets, " ")
	}
	if len(v.Via) > 0 {
		s += "\n    via: " + strings.Join(v.Via, " -> ")
	}
	return s
}

func errorText(e lint.PackageError) string {
	s := e.Message
	if e.Package != "" {
		s = e.Package + ": " + s
	}
	if e.Target != "" {
		s += " [" + e.Target + "]"
	}
	return s
}

func unusedText(e config.Exception) string {
	return fmt.Sprintf("unused exception: rule %s, package %s", e.Rule, e.Package)
}

func shorten(dir, file string) string {
	if rel, err := filepath.Rel(dir, file); err == nil && filepath.IsLocal(rel) {
		return rel
	}
	return file
}
