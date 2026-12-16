package lint

import (
	"context"
	"fmt"
	"go/token"
	"go/types"
	"regexp"
	"slices"
	"strings"

	"github.com/aethiopicuschan/purego-lint/internal/golist"
	"github.com/aethiopicuschan/purego-lint/internal/paths"
	"github.com/aethiopicuschan/purego-lint/internal/source"
	"github.com/aethiopicuschan/purego-lint/pkg/config"
	"github.com/aethiopicuschan/purego-lint/pkg/rule"
)

// cgoCheck finds packages that cannot be used when cgo is disabled. The go
// command hides files that need cgo in that case, so the check compares what it
// lists with cgo enabled and disabled.
type cgoCheck struct {
	*linter
	target config.Target
	off    *graph // packages with cgo disabled
	on     *graph // packages with cgo enabled

	// hidden maps import paths to the files that are only built with cgo.
	hidden map[string][]string
	// excluded is like hidden, for files that are excluded by the configuration
	// or whose use of cgo is allowed by an ignore comment.
	excluded map[string][]string
	// found collects the import paths of packages that need cgo.
	found map[string]bool
	// unmatched holds the pattern warnings of the listing with cgo enabled.
	unmatched []string
}

func (c *cgoCheck) run(ctx context.Context) error {
	withCgo := env(c.target)
	withCgo.Cgo = true
	pkgs, unmatched, err := golist.List(ctx, c.dir, withCgo, c.patterns)
	if err != nil {
		return err
	}
	c.on, c.unmatched = newGraph(pkgs), unmatched
	c.hidden, c.excluded = map[string][]string{}, map[string][]string{}
	for _, p := range c.on.order {
		var visible []string
		if off := c.off.pkgs[p.ImportPath]; off != nil {
			visible = join(off.Dir, off.GoFiles)
		}
		for _, f := range join(p.Dir, p.CgoFiles, p.GoFiles, p.SwigFiles, p.SwigCXXFiles) {
			if slices.Contains(visible, f) {
				continue
			}
			files := c.hidden
			if c.cfg.Exclude.MatchesPackage(p.ImportPath) || c.excludesFile(f) ||
				!c.on.isDependency(p) && ignoresCgo(f) {
				files = c.excluded
			}
			files[p.ImportPath] = append(files[p.ImportPath], f)
		}
	}

	c.checkEmpty()
	if c.cfg.Enabled(rule.NoCgo) {
		c.checkRuntimeCgo()
		c.checkTypes()
	}
	return ctx.Err()
}

// checkEmpty reports packages without any Go file when cgo is disabled. They
// vanish from wildcard matches, or fail to load when something imports them.
func (c *cgoCheck) checkEmpty() {
	for _, p := range c.on.order {
		g, off := c.off, c.off.pkgs[p.ImportPath]
		if off == nil {
			if p.DepOnly {
				continue // only imported by hidden files
			}
			g, off = c.on, p
		} else if len(off.GoFiles) > 0 {
			continue
		}
		if len(c.hidden[p.ImportPath]) == 0 {
			if len(c.excluded[p.ImportPath]) > 0 {
				c.found[p.ImportPath] = true // known to need cgo, but not reported
				c.checkAccepted(p)
			}
			continue
		}
		if !c.inspects(g, off) || !c.cfg.Enabled(rule.NoCgo) {
			continue
		}
		if !c.report(p.ImportPath, g.via(p.ImportPath), "", "package has no Go files when cgo is disabled") {
			c.checkAccepted(p)
		}
	}
}

// checkAccepted inspects a package that is allowed to need cgo. The other rules
// still apply to it, and to what only it brings into the build.
func (c *cgoCheck) checkAccepted(p *golist.Package) {
	for _, dep := range c.on.reachable(p) {
		visible := c.off.pkgs[dep.ImportPath]
		if (visible == nil || len(visible.GoFiles) == 0) && c.inspects(c.on, dep) {
			c.checkPackage(c.on, dep, c.target)
		}
	}
}

// ignoresCgo reports whether a file imports "C" only under ignore comments.
func ignoresCgo(file string) bool {
	if source.Classify(file) != source.Go {
		return false
	}
	imports, _ := source.Imports(file)
	found := false
	for _, i := range imports {
		if i.Path == "C" {
			if !i.Ignore.Matches(string(rule.NoCgo)) {
				return false
			}
			found = true
		}
	}
	return found
}

// checkRuntimeCgo reports imports of runtime/cgo, which compile without cgo but
// do not link.
func (c *cgoCheck) checkRuntimeCgo() {
	for _, p := range c.off.order {
		if !slices.Contains(p.Imports, "runtime/cgo") || !c.inspects(c.off, p) {
			continue
		}
		for _, f := range join(p.Dir, p.GoFiles) {
			imports, _ := source.Imports(f)
			for _, i := range imports {
				if i.Path == "runtime/cgo" && !c.excludesFile(f) &&
					(c.off.isDependency(p) || !i.Ignore.Matches(string(rule.NoCgo))) {
					c.add(Violation{
						Rule: rule.NoCgo, Package: p.ImportPath, Via: c.off.via(p.ImportPath),
						File: f, Line: i.Pos.Line, Column: i.Pos.Column,
						Message: `import "runtime/cgo" requires cgo`,
					}, c.target.String())
				}
			}
		}
	}
}

// checkTypes reports packages that use something declared in a hidden file.
// Type-checking is slow, so it only happens when a hidden file could matter.
func (c *cgoCheck) checkTypes() {
	type declarations struct{ hidden, excluded declared }
	affected := map[*golist.Package]declarations{}
	for _, p := range c.off.order {
		if len(p.GoFiles) == 0 || p.Error != nil || !c.inspects(c.off, p) {
			continue
		}
		var hidden, excluded []string
		for _, dep := range c.off.reachable(p) {
			hidden = append(hidden, c.hidden[dep.ImportPath]...)
			excluded = append(excluded, c.excluded[dep.ImportPath]...)
		}
		if len(hidden) > 0 {
			affected[p] = declarations{newDeclared(hidden), newDeclared(excluded)}
		}
	}
	if len(affected) == 0 {
		return
	}

	type cause struct{ pkg, file string }
	reported := map[cause]bool{}
	checker := &typeChecker{
		fset:  token.NewFileSet(),
		pkgs:  c.off.all,
		sizes: types.SizesFor("gc", c.target.GOARCH),
		done:  map[string]*types.Package{},
		full:  func(p *golist.Package) bool { _, ok := affected[p]; return ok },
		report: func(p *golist.Package, pos token.Position, message string) {
			// Failed imports are reported for the imported package, and lines
			// starting with a tab continue the previous message.
			if c.excludesFile(pos.Filename) || strings.HasPrefix(message, "could not import") || strings.HasPrefix(message, "\t") {
				return
			}
			name := pos.Filename
			if rel, ok := paths.Below(c.dir, name); ok {
				name = rel
			}
			text := fmt.Sprintf("%s:%d:%d: %s", name, pos.Line, pos.Column, message)
			if file := affected[p].hidden.find(message); file != "" {
				if key := (cause{p.ImportPath, file}); !reported[key] {
					reported[key] = true
					c.report(p.ImportPath, c.off.via(p.ImportPath), file, "package does not compile when cgo is disabled: "+text)
				}
			} else if affected[p].excluded.find(message) == "" {
				c.addError(p.ImportPath, c.target.String(), text)
			}
		},
	}
	for _, p := range c.off.order {
		if _, ok := affected[p]; ok {
			// Errors have been passed to report.
			_, _ = checker.check(p.ImportPath)
		}
	}
}

// report records a violation. It points at import "C" in the file causing it,
// or in the first file that has one if the cause is "" or in another package.
// It returns false if an exception suppressed the violation.
func (c *cgoCheck) report(pkg string, via []string, cause, message string) bool {
	c.found[pkg] = true
	v := Violation{Rule: rule.NoCgo, Package: pkg, Via: via, Message: message}
	files := c.hidden[pkg]
	if slices.Contains(files, cause) {
		files = []string{cause}
	}
	for i, f := range files {
		if i == 0 {
			v.File = f
		}
		if source.Classify(f) != source.Go {
			continue
		}
		imports, _ := source.Imports(f)
		if j := slices.IndexFunc(imports, func(i source.Import) bool { return i.Path == "C" }); j >= 0 {
			v.File, v.Line, v.Column = f, imports[j].Pos.Line, imports[j].Pos.Column
			break
		}
	}
	return c.add(v, c.target.String())
}

// declared maps names to the file declaring them. The name "" stands for any
// name, for SWIG files whose declarations are generated.
type declared map[string]string

func newDeclared(files []string) declared {
	d := declared{}
	for _, f := range files {
		if source.Classify(f) != source.Go {
			d[""] = f
			continue
		}
		for _, name := range source.Declared(f) {
			if _, ok := d[name]; !ok {
				d[name] = f
			}
		}
	}
	return d
}

var identifier = regexp.MustCompile(`[\pL_][\pL\pN_]*`)

// find returns the file declaring a name whose absence a type error complains
// about, or "" if there is none. This separates errors caused by disabling cgo
// from unrelated ones.
func (d declared) find(message string) string {
	if !strings.Contains(message, "undefined") && !strings.Contains(message, "missing method") {
		return ""
	}
	for _, name := range identifier.FindAllString(message, -1) {
		if f, ok := d[name]; ok {
			return f
		}
	}
	return d[""]
}
