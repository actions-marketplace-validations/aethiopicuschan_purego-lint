package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aethiopicuschan/purego-lint/internal/cli"
	"github.com/aethiopicuschan/purego-lint/pkg/lint"
)

func TestRun(t *testing.T) {
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOWORK", "off")
	dir := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(wantCode int, args ...string) (string, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if code := cli.Run(t.Context(), dir, args, &stdout, &stderr); code != wantCode {
			t.Errorf("%q: exit code %d, want %d\n%s%s", args, code, wantCode, &stdout, &stderr)
		}
		return stdout.String(), stderr.String()
	}

	write("go.mod", "module example.com/m\n\ngo 1.21\n")
	write("a.go", "package m\n\nimport _ \"unsafe\"\n")
	run(cli.ExitOK)
	if stdout, _ := run(cli.ExitOK, "-h"); !strings.Contains(stdout, "purego-lint [flags] [packages]") {
		t.Errorf("help = %q", stdout)
	}
	if stdout, _ := run(cli.ExitOK, "--version"); !strings.HasPrefix(stdout, "purego-lint version ") {
		t.Errorf("version = %q", stdout)
	}
	if stdout, stderr := run(cli.ExitError, "--no-such-flag"); stdout != "" || stderr != "purego-lint: unknown flag: --no-such-flag\n" {
		t.Errorf("stdout = %q, stderr = %q", stdout, stderr)
	}
	// Names of cobra's default commands are packages too.
	for _, name := range []string{"completion", "help"} {
		if _, stderr := run(cli.ExitError, name); !strings.Contains(stderr, name) {
			t.Errorf("%s: stderr = %q", name, stderr)
		}
	}
	run(cli.ExitError, "--format", "xml")
	run(cli.ExitError, "--config", "missing.yaml")

	write(".purego.yaml", "version: 1\nrules: {no-unsafe: true}\n")
	stdout, _ := run(cli.ExitViolations)
	if want := "a.go:3:8: import \"unsafe\" is not allowed (no-unsafe)\n"; !strings.HasPrefix(stdout, want) {
		t.Errorf("stdout = %q, want prefix %q", stdout, want)
	}
	stdout, _ = run(cli.ExitViolations, "--format", "json")
	// Flags can follow the packages, unless they are separated by "--".
	if after, _ := run(cli.ExitViolations, "./...", "--format", "json"); after != stdout {
		t.Errorf("flag after the packages: %q, want %q", after, stdout)
	}
	if after, _ := run(cli.ExitViolations, "--format", "json", "--", "./..."); after != stdout {
		t.Errorf("packages after --: %q, want %q", after, stdout)
	}
	var r lint.Result
	if err := json.Unmarshal([]byte(stdout), &r); err != nil || len(r.Violations) != 1 {
		t.Errorf("JSON output: %v\n%s", err, stdout)
	}
	if stdout, stderr := run(cli.ExitViolations, "packages"); stdout != "example.com/m\n" || stderr != "" {
		t.Errorf("packages output = %q, stderr = %q", stdout, stderr)
	}
	if stdout, stderr := run(cli.ExitViolations, "packages", "--show-exceptions"); !strings.HasPrefix(stdout, "example.com/m\n\nexceptions:\n") ||
		!strings.Contains(stdout, "rule: no-unsafe") ||
		!strings.Contains(stdout, "package: example.com/m") || stderr != "" {
		t.Errorf("packages --show-exceptions output = %q, stderr = %q", stdout, stderr)
	}

	write("b.go", "package m\n\nimport _ \"example.com/missing\"\n")
	if _, stderr := run(cli.ExitError); !strings.Contains(stderr, "example.com/missing") {
		t.Errorf("stderr = %q", stderr)
	}

	write(".purego.yaml", "version: 1\nrules: {no-such-rule: true}\n")
	if _, stderr := run(cli.ExitError); !strings.Contains(stderr, "unknown rule") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestRunGitHub(t *testing.T) {
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOWORK", "off")
	// The repository is checked out below the workspace.
	workspace := t.TempDir()
	t.Setenv("GITHUB_WORKSPACE", workspace)
	dir := filepath.Join(workspace, "repo", "mod")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(workspace, "repo", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.21\n",
		"c.go":   "package m\n\nimport \"C\"\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		args []string
		code int
		want string
	}{
		{nil, cli.ExitViolations, ",file=mod/c.go,line=3,col=8::mod/c.go:3:8: "},
		{[]string{"--config", "missing.yaml"}, cli.ExitError, "::error title=purego-lint::open missing.yaml"},
	} {
		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), dir, append([]string{"--format", "github"}, tt.args...), &stdout, &stderr)
		if code != tt.code || !strings.Contains(stdout.String(), tt.want) || stderr.Len() > 0 {
			t.Errorf("%q: exit code %d\nstdout: %s\nstderr: %s", tt.args, code, &stdout, &stderr)
		}
	}
}
