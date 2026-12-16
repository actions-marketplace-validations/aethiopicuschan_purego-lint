// Package cli implements the purego-lint command.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/aethiopicuschan/purego-lint/internal/report"
	"github.com/aethiopicuschan/purego-lint/pkg/config"
	"github.com/aethiopicuschan/purego-lint/pkg/lint"
)

// Exit codes.
const (
	ExitOK         = 0
	ExitViolations = 1
	ExitError      = 2
)

// Run executes the command in dir and returns its exit code.
func Run(ctx context.Context, dir string, args []string, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		_, _ = fmt.Fprintf(stderr, "purego-lint: %v\n", err)
		return ExitError
	}

	flags := flag.NewFlagSet("purego-lint", flag.ContinueOnError)
	flags.SetOutput(stderr)
	configPath := flags.String("config", "", "configuration `file` (default: nearest "+config.FileName+" up to the module root)")
	format := flags.String("format", "text", "output `format`: text, json or github")
	flags.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: purego-lint [flags] [packages]")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return ExitOK
	} else if err != nil {
		return ExitError
	}
	if !slices.Contains([]string{"text", "json", "github"}, *format) {
		return fail(fmt.Errorf("unknown format %q", *format))
	}

	path := *configPath
	if path == "" {
		var err error
		if path, err = config.Find(dir); err != nil {
			return fail(err)
		}
	}
	cfg := config.Default()
	if path != "" {
		var err error
		if cfg, err = config.Load(path); err != nil {
			return fail(err)
		}
	}

	result, err := lint.Run(ctx, lint.Options{Dir: dir, Patterns: flags.Args(), Config: cfg})
	if err != nil {
		return fail(err)
	}
	switch *format {
	case "json":
		err = report.JSON(stdout, result)
	case "github":
		root := os.Getenv("GITHUB_WORKSPACE")
		if root == "" {
			root = dir
		}
		err = report.GitHub(stdout, root, result)
	default:
		err = report.Text(stdout, stderr, dir, result)
	}
	switch {
	case err != nil:
		return fail(err)
	case len(result.Errors) > 0:
		return ExitError
	case len(result.Violations) > 0:
		return ExitViolations
	}
	return ExitOK
}
