// Package golist queries packages and modules through the go command.
package golist

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Module is the subset of the go command's module data that is needed.
type Module struct {
	Path string
	Dir  string
	Main bool
}

// PackageError is a problem the go command found in a package.
type PackageError struct {
	Pos string
	Err string
}

// Package is the subset of `go list -json` output that is needed.
type Package struct {
	Dir        string
	ImportPath string
	Name       string
	Standard   bool
	DepOnly    bool
	Module     *Module
	Imports    []string
	// TestImports and XTestImports are the imports of the package's own tests.
	TestImports  []string
	XTestImports []string
	ImportMap    map[string]string
	Error        *PackageError

	GoFiles      []string
	CgoFiles     []string
	CFiles       []string
	CXXFiles     []string
	MFiles       []string
	HFiles       []string
	FFiles       []string
	SFiles       []string
	SwigFiles    []string
	SwigCXXFiles []string
	SysoFiles    []string
}

const fields = "Dir,ImportPath,Name,Standard,DepOnly,Module,Imports,TestImports,XTestImports,ImportMap,Error," +
	"GoFiles,CgoFiles,CFiles,CXXFiles,MFiles,HFiles,FFiles,SFiles,SwigFiles,SwigCXXFiles,SysoFiles"

// Env is a build configuration.
type Env struct {
	GOOS, GOARCH string
	Cgo          bool
	Tags         []string
}

func (e Env) environ() []string {
	cgo := "0"
	if e.Cgo {
		cgo = "1"
	}
	return []string{"GOOS=" + e.GOOS, "GOARCH=" + e.GOARCH, "CGO_ENABLED=" + cgo}
}

// List returns the packages matching patterns and all their dependencies.
// The second result holds the go command's warnings about
// patterns that matched nothing.
func List(ctx context.Context, dir string, env Env, patterns []string) ([]*Package, []string, error) {
	args := []string{"list", "-e", "-deps", "-json=" + fields}
	// Pass -tags even when empty, to override any tags set in GOFLAGS.
	args = append(args, "-tags="+strings.Join(env.Tags, ","), "--")
	out, stderr, err := runAll(ctx, dir, env.environ(), append(args, patterns...)...)
	if err != nil {
		return nil, nil, err
	}
	var unmatched []string
	for line := range strings.Lines(stderr) {
		line = strings.TrimSpace(line)
		if strings.HasSuffix(line, "matched no packages") {
			unmatched = append(unmatched, strings.TrimPrefix(line, "go: warning: "))
		}
	}
	var pkgs []*Package
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		p := new(Package)
		if err := dec.Decode(p); errors.Is(err, io.EOF) {
			return pkgs, unmatched, nil
		} else if err != nil {
			return nil, nil, fmt.Errorf("decoding go list output: %w", err)
		}
		pkgs = append(pkgs, p)
	}
}

// Host returns the go command's current GOOS and GOARCH.
func Host(ctx context.Context, dir string) (goos, goarch string, err error) {
	out, err := run(ctx, dir, nil, "env", "GOOS", "GOARCH")
	if err != nil {
		return "", "", err
	}
	f := strings.Fields(string(out))
	if len(f) != 2 {
		return "", "", fmt.Errorf("unexpected go env output %q", out)
	}
	return f[0], f[1], nil
}

// Platforms returns the supported "goos/goarch" pairs.
func Platforms(ctx context.Context, dir string) (map[string]bool, error) {
	out, err := run(ctx, dir, nil, "tool", "dist", "list")
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for p := range strings.FieldsSeq(string(out)) {
		set[p] = true
	}
	return set, nil
}

// Root returns the root of the main module that contains dir. Outside of a
// module, it returns the root of the workspace.
func Root(ctx context.Context, dir string) (string, error) {
	mod, err := MainModule(ctx, dir)
	if err == nil {
		return mod.Dir, nil
	}
	out, werr := run(ctx, dir, nil, "env", "GOWORK")
	if werr != nil {
		return "", werr
	}
	if work := strings.TrimSpace(string(out)); work != "" && work != "off" {
		return filepath.Dir(work), nil
	}
	return "", err
}

// MainModule returns the main module that contains dir.
func MainModule(ctx context.Context, dir string) (*Module, error) {
	out, err := run(ctx, dir, nil, "env", "GOMOD")
	if err != nil {
		return nil, err
	}
	gomod := strings.TrimSpace(string(out))
	if gomod == "" || gomod == os.DevNull {
		return nil, fmt.Errorf("%s is not inside a Go module", dir)
	}
	// A workspace has several main modules, so select the one owning gomod.
	out, err = run(ctx, dir, nil, "list", "-m", "-json=Path,Dir,Main")
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		m := new(Module)
		if err := dec.Decode(m); errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("module at %s is not a main module", filepath.Dir(gomod))
		} else if err != nil {
			return nil, fmt.Errorf("decoding go list -m output: %w", err)
		}
		if m.Dir == filepath.Dir(gomod) {
			return m, nil
		}
	}
}

// Ignored returns the paths of the ignore directives in the go.mod of m.
func Ignored(ctx context.Context, m *Module) ([]string, error) {
	out, err := run(ctx, m.Dir, nil, "mod", "edit", "-json")
	if err != nil {
		return nil, err
	}
	var file struct{ Ignore []struct{ Path string } }
	if err := json.Unmarshal(out, &file); err != nil {
		return nil, fmt.Errorf("decoding go mod edit output: %w", err)
	}
	var paths []string
	for _, i := range file.Ignore {
		paths = append(paths, i.Path)
	}
	return paths, nil
}

func run(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	out, _, err := runAll(ctx, dir, env, args...)
	return out, err
}

func runAll(ctx context.Context, dir string, env []string, args ...string) ([]byte, string, error) {
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, "", fmt.Errorf("go %s: %w\n%s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), stderr.String(), nil
}

// String returns the full message, including its position when known.
func (e *PackageError) String() string {
	if e.Pos != "" {
		return e.Pos + ": " + e.Err
	}
	return e.Err
}
