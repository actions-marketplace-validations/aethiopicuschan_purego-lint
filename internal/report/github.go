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
	// GitHub drops annotations above a limit, so start with the most important.
	for _, e := range r.Errors {
		command(&b, "error", []string{"title=purego-lint"}, errorText(e))
	}
	for _, v := range r.Violations {
		v.File = below(root, v.File)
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
	for _, e := range r.UnusedExceptions {
		command(&b, "warning", []string{"title=purego-lint"}, unusedText(e))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// GitHubError writes an error that prevented the run as a workflow command.
func GitHubError(w io.Writer, err error) error {
	var b strings.Builder
	command(&b, "error", []string{"title=purego-lint"}, err.Error())
	_, werr := io.WriteString(w, b.String())
	return werr
}

// below rewrites file to start with root if it is inside root but reached
// through different symbolic links. Otherwise it returns file unchanged.
func below(root, file string) string {
	if file == "" || !filepath.IsAbs(shorten(root, file)) {
		return file
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return file
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(file))
	if err != nil {
		return file
	}
	if rel := shorten(realRoot, filepath.Join(dir, filepath.Base(file))); !filepath.IsAbs(rel) {
		return filepath.Join(root, rel)
	}
	return file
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
