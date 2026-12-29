# PureGo Lint

[![License: MIT](https://img.shields.io/badge/License-MIT-brightgreen?style=flat-square)](/LICENSE)
[![GitHub Marketplace](https://img.shields.io/github/v/release/aethiopicuschan/purego-lint?label=Marketplace&logo=github)](https://github.com/marketplace/actions/purego-lint)
[![Go Reference](https://pkg.go.dev/badge/github.com/aethiopicuschan/purego-lint.svg)](https://pkg.go.dev/github.com/aethiopicuschan/purego-lint/pkg)
[![CI](https://github.com/aethiopicuschan/purego-lint/actions/workflows/ci.yaml/badge.svg)](https://github.com/aethiopicuschan/purego-lint/actions/workflows/ci.yaml)
[![codecov](https://codecov.io/gh/aethiopicuschan/purego-lint/graph/badge.svg?token=tl0jE9a7wb)](https://codecov.io/gh/aethiopicuschan/purego-lint)

A linter that checks that a Go module is pure Go. "Pure Go" means different things to different projects, so a configuration file decides what is forbidden.

## Installation

```sh
# Install the latest release
go install github.com/aethiopicuschan/purego-lint@latest

# Install from homebrew
brew tap aethiopicuschan/tap
brew install aethiopicuschan/tap/purego-lint
```

## Usage

```sh
purego-lint ./...
purego-lint packages ./...
purego-lint packages --show-exceptions ./...
```

The `packages` subcommand prints each package with a violation once, using its
import path. Add `--show-exceptions` to also print `.purego.yaml` entries that
ignore each reported rule in that package. Replace the suggested reason with
the reason for allowing the exception, then add the entries under the existing
`exceptions:` key in your config (or create that key if needed).

The `go` command must be available in `PATH`.

| Flag              | Description                                                                                  |
| ----------------- | -------------------------------------------------------------------------------------------- |
| `--config file`   | Configuration file. Defaults to the nearest `.purego.yaml`, searching up to the module root. |
| `--format format` | `text` (default), `json`, or `github` for GitHub Actions annotations.                        |
| `-v`, `--version` | Print the version.                                                                           |
| `-h`, `--help`    | Print the help.                                                                              |

| Exit code | Meaning                                                    |
| --------- | ---------------------------------------------------------- |
| 0         | No violations                                              |
| 1         | Violations found                                           |
| 2         | Invalid configuration, or something could not be inspected |

## GitHub Actions

```yaml
steps:
  - uses: actions/checkout@v4
  - uses: actions/setup-go@v5
    with:
      go-version-file: go.mod
  - uses: aethiopicuschan/purego-lint@v1
```

The action runs on Linux, macOS and Windows runners. It needs Go 1.21 or later,
and downloads the Go version that purego-lint itself requires if necessary.

Violations are shown as annotations on the affected lines. GitHub limits the
number of annotations per step, but the job log always has the full list.

| Input               | Description                                                                                  |
| ------------------- | -------------------------------------------------------------------------------------------- |
| `packages`          | Package patterns, separated by whitespace. Defaults to `./...`.                              |
| `config`            | Configuration file, relative to `working-directory`. Defaults to the nearest `.purego.yaml`. |
| `working-directory` | Directory to run in. Defaults to the workspace.                                              |

## Configuration

Everything except `version` is optional.

```yaml
version: 1
mode: build # build (default) or files
dependencies: true # also inspect other modules (default)

targets: # defaults to the current platform with cgo disabled
  - { goos: linux, goarch: amd64, cgo: false }
  - { goos: darwin, goarch: arm64, cgo: false, tags: [purego] }

rules:
  no-assembly: true
  no-unsafe: true

exceptions:
  - rule: no-assembly
    package: golang.org/x/sys/... # "/..." also matches subpackages
    reason: Required for system calls
```

Unknown keys and rule names are errors. Exceptions need a reason, and unused
ones are reported as warnings.

### Excluding code

```yaml
exclude:
  packages:
    - example.com/app/internal/legacy/...
  files:
    - internal/gen/**
    - "**/*_generated.go"
```

Excluded packages and files are not inspected by any rule. To allow a single rule
and keep the others, use `exceptions` instead.

- `packages` takes import paths, including those of dependencies. `/...` also
  matches subpackages. What an excluded package imports is still inspected.
- `files` takes patterns relative to the module root, or to the workspace root
  outside of a module. `*` matches within one path
  element, and `**` matches any number of directories. Use `dir/**` for everything
  in a directory.

In `build` mode, problems caused by the absence of excluded cgo files are not
reported either. An excluded file that the go command cannot parse still causes
an error, because its package cannot be built.

### Ignoring a line

A comment suppresses violations on the next line of code:

```go
import (
	"fmt"
	// ignore-purego-lint-next-line
	"unsafe"
)
```

It can be limited to some rules, and give a reason after `--`:

```go
// ignore-purego-lint-next-line no-unsafe -- needed for mmap
import "unsafe"
```

Blank lines and other comments in between are skipped. Leave a blank line before
`import "C"` and its preamble, because cgo compiles the comment directly above
`import "C"` as C code:

```go
// ignore-purego-lint-next-line no-cgo

// #include <stdio.h>
import "C"
```

Comments in other modules have no effect. Violations that concern a whole file,
such as assembly, have no line to ignore. Use `exclude` or `exceptions` for them.

### Rules

| Rule               | Forbids                                     | Default |
| ------------------ | ------------------------------------------- | ------- |
| `no-cgo`           | `import "C"`, and packages that require cgo | on      |
| `no-c-source`      | C, C++, Objective-C, Fortran and SWIG files | on      |
| `no-binary-object` | `.syso` files                               | on      |
| `no-assembly`      | Assembly files                              | off     |
| `no-unsafe`        | `import "unsafe"`                           | off     |

`all: true` enables every rule, including rules added in later versions. Other
entries in `rules` then have no effect, even if they are `false`:

```yaml
rules:
  all: true
```

`no-c-source` does not report headers that belong to assembly. In `files` mode
this covers headers in the same directory as assembly files and no C code.

### Modes

**`build`** inspects the files the go command selects for each target. Test
files are not inspected. Optional cgo code is allowed when the target sets
`cgo: false` and the package compiles without it. To verify that, `no-cgo`
type-checks the packages that depend on files that are only built with cgo. A
file is reported if something needs its declarations. Problems that only the
assembler or the linker would find, such as `//go:linkname` to a file that needs
cgo, are not detected. Compile errors that have nothing to do with cgo are not
reported.

Compiling does not prove that a package works. `github.com/mattn/go-sqlite3`,
for example, compiles without cgo but only returns errors. Use `files` mode or a
target with `cgo: true` to find such packages.

Only the listed `tags` are used. Tags in `GOFLAGS` have no effect.

**`files`** inspects every file in the module, including tests, regardless of
build constraints. It skips directories that `./...` does not match: `testdata`,
`vendor`, nested modules, names starting with `.` or `_`, and `ignore` directives
in `go.mod`. Packages in them are still inspected if the module imports them.
Dependencies are inspected one package directory at a time, without their tests.
`targets` only determines which dependencies are found.

The standard library is never inspected. With `dependencies: false`, problems
inside other modules are not reported, even if they require cgo.

## Library

`purego-lint` can be used as a library. The following example checks the current module for unsafe code.

```go
cfg := config.Default()
cfg.Rules[rule.NoUnsafe] = true

result, err := lint.Run(ctx, lint.Options{Dir: ".", Config: cfg})
```

| Package      | Purpose                           |
| ------------ | --------------------------------- |
| `pkg/lint`   | Runs the checks                   |
| `pkg/config` | Loads and validates configuration |
| `pkg/rule`   | Lists the rules                   |

A module is clean only if both `result.Violations` and `result.Errors` are empty.
