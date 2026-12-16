// Package report renders lint results.
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"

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
		pos := v.Package
		if v.File != "" {
			pos = shorten(dir, v.File)
		}
		if v.Line > 0 {
			pos = fmt.Sprintf("%s:%d:%d", pos, v.Line, v.Column)
		}
		fmt.Fprintf(&b, "%s: %s (%s)\n", pos, v.Message, v.Rule)
		if len(v.Targets) > 0 {
			fmt.Fprintf(&b, "    targets: %s\n", strings.Join(v.Targets, " "))
		}
		if len(v.Via) > 0 {
			fmt.Fprintf(&b, "    via: %s\n", strings.Join(v.Via, " -> "))
		}
	}
	if _, err := io.WriteString(out, b.String()); err != nil {
		return err
	}

	b.Reset()
	for _, e := range r.Errors {
		b.WriteString("error: ")
		if e.Package != "" {
			b.WriteString(e.Package + ": ")
		}
		b.WriteString(e.Message)
		if e.Target != "" {
			b.WriteString(" [" + e.Target + "]")
		}
		b.WriteByte('\n')
	}
	for _, e := range r.UnusedExceptions {
		fmt.Fprintf(&b, "warning: unused exception: rule %s, package %s\n", e.Rule, e.Package)
	}
	_, err := io.WriteString(diag, b.String())
	return err
}

func shorten(dir, file string) string {
	if rel, err := filepath.Rel(dir, file); err == nil && filepath.IsLocal(rel) {
		return rel
	}
	return file
}
