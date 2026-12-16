package report

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/aethiopicuschan/purego-lint/pkg/lint"
)

// GitHub writes the result as GitHub Actions workflow commands, which show up
// as annotations. Only files below root, the repository, can be annotated.
func GitHub(w io.Writer, root string, r *lint.Result) error {
	var b strings.Builder
	for _, v := range r.Violations {
		props := []string{"title=" + escapeProperty("purego-lint: "+string(v.Rule))}
		// The job log shows only the message, so it has to contain the location.
		message := location(root, v) + ": " + v.Message + details(v)
		if file := shorten(root, v.File); v.File != "" && !filepath.IsAbs(file) {
			props = append(props, "file="+escapeProperty(filepath.ToSlash(file)))
			if v.Line > 0 {
				props = append(props, fmt.Sprintf("line=%d,col=%d", v.Line, v.Column))
			}
		}
		command(&b, "error", props, message)
	}
	for _, e := range r.Errors {
		command(&b, "error", []string{"title=purego-lint"}, errorText(e))
	}
	for _, e := range r.UnusedExceptions {
		command(&b, "warning", []string{"title=purego-lint"}, unusedText(e))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func command(b *strings.Builder, name string, props []string, message string) {
	fmt.Fprintf(b, "::%s %s::%s\n", name, strings.Join(props, ","), escapeData(message))
}

func escapeData(s string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(s)
}

func escapeProperty(s string) string {
	return strings.NewReplacer(":", "%3A", ",", "%2C").Replace(escapeData(s))
}
