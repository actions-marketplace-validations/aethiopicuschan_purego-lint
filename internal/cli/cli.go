// Package cli implements the purego-lint command.
package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"

	"github.com/aethiopicuschan/purego-lint/internal/report"
	"github.com/aethiopicuschan/purego-lint/pkg/config"
	"github.com/aethiopicuschan/purego-lint/pkg/lint"
	"github.com/spf13/cobra"
)

// Exit codes.
const (
	ExitOK         = 0
	ExitViolations = 1
	ExitError      = 2
)

type options struct {
	config string
	format string
}

// Run executes the command in dir and returns its exit code.
func Run(ctx context.Context, dir string, args []string, stdout, stderr io.Writer) int {
	var opts options
	code := ExitOK
	rootCmd := &cobra.Command{
		Use:   "purego-lint [flags] [packages]",
		Short: "Check that a Go module is pure Go",
		Args:  cobra.ArbitraryArgs,
		// Errors are reported below, in the requested format.
		SilenceErrors: true,
		SilenceUsage:  true,
		// A package can be named completion.
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
		RunE: func(cmd *cobra.Command, patterns []string) error {
			var err error
			code, err = inspect(cmd.Context(), dir, patterns, opts, stdout, stderr)
			return err
		},
	}
	bi, ok := debug.ReadBuildInfo()
	if ok && bi.Main.Version != "" {
		rootCmd.Version = bi.Main.Version
	} else {
		rootCmd.Version = "unknown"
	}
	rootCmd.Flags().StringVar(&opts.config, "config", "", "configuration `file` (default: nearest "+config.FileName+" up to the module root)")
	rootCmd.Flags().StringVar(&opts.format, "format", "text", "output `format`: text, json or github")
	rootCmd.SetOut(stdout)
	rootCmd.SetErr(stderr)
	// Cobra reads os.Args if the arguments are nil.
	rootCmd.SetArgs(append([]string{}, args...))

	if err := rootCmd.ExecuteContext(ctx); err != nil {
		if opts.format == "github" {
			_ = report.GitHubError(stdout, err)
		} else {
			_, _ = fmt.Fprintf(stderr, "purego-lint: %v\n", err)
		}
		return ExitError
	}
	return code
}

// inspect checks the packages that match patterns, and returns the exit code
// unless there is an error.
func inspect(ctx context.Context, dir string, patterns []string, opts options, stdout, stderr io.Writer) (int, error) {
	if !slices.Contains([]string{"text", "json", "github"}, opts.format) {
		return 0, fmt.Errorf("unknown format %q", opts.format)
	}

	path := opts.config
	if path == "" {
		var err error
		if path, err = config.Find(dir); err != nil {
			return 0, err
		}
	}
	cfg := config.Default()
	if path != "" {
		var err error
		if cfg, err = config.Load(path); err != nil {
			return 0, err
		}
	}

	result, err := lint.Run(ctx, lint.Options{Dir: dir, Patterns: patterns, Config: cfg})
	if err != nil {
		return 0, err
	}
	switch opts.format {
	case "json":
		err = report.JSON(stdout, result)
	case "github":
		err = report.GitHub(stdout, repositoryRoot(dir), result)
	default:
		err = report.Text(stdout, stderr, dir, result)
	}
	switch {
	case err != nil:
		return 0, err
	case len(result.Errors) > 0:
		return ExitError, nil
	case len(result.Violations) > 0:
		return ExitViolations, nil
	}
	return ExitOK, nil
}

// repositoryRoot returns the directory annotation paths are relative to. The
// workspace is only a fallback, because a checkout can be in a subdirectory.
func repositoryRoot(dir string) string {
	for d := dir; ; d = filepath.Dir(d) {
		// Submodules have a .git file instead, and are part of the outer repository.
		if info, err := os.Stat(filepath.Join(d, ".git")); err == nil && info.IsDir() {
			return d
		}
		if d == filepath.Dir(d) {
			break
		}
	}
	if workspace := os.Getenv("GITHUB_WORKSPACE"); workspace != "" {
		return workspace
	}
	return dir
}
