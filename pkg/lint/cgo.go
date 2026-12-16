package lint

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/aethiopicuschan/purego-lint/internal/golist"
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
	pkgs, unmatched, err := golist.List(ctx, c.dir, withCgo, false, c.patterns)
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
	c.checkRuntimeCgo()
	return c.checkCompile(ctx)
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
		if !c.inspects(g, off) {
			continue
		}
		if !c.report(p.ImportPath, g.via(p.ImportPath), "package has no Go files when cgo is disabled") {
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

// checkCompile reports packages that use something declared in a hidden file.
// Compiling is slow, so it only happens when a hidden file could matter.
func (c *cgoCheck) checkCompile(ctx context.Context) error {
	affected, excluded := map[string][]string{}, map[string][]string{}
	for _, p := range c.off.order {
		if len(p.GoFiles) == 0 || !c.inspects(c.off, p) {
			continue
		}
		for _, dep := range c.off.reachable(p) {
			affected[p.ImportPath] = append(affected[p.ImportPath], c.hidden[dep.ImportPath]...)
			excluded[p.ImportPath] = append(excluded[p.ImportPath], c.excluded[dep.ImportPath]...)
		}
		if len(affected[p.ImportPath]) == 0 {
			delete(affected, p.ImportPath)
		}
	}
	if len(affected) == 0 {
		return nil
	}
	compiled, _, err := golist.List(ctx, c.dir, env(c.target), true, c.patterns)
	if err != nil {
		return err
	}
	for _, p := range compiled {
		off := c.off.pkgs[p.ImportPath]
		if off == nil || p.Error == nil || off.Error != nil || len(off.GoFiles) == 0 || !c.inspects(c.off, off) {
			continue
		}
		if reason := missingDeclaration(p.Error.Err, affected[p.ImportPath]); reason != "" {
			c.report(p.ImportPath, c.off.via(p.ImportPath), "package does not compile when cgo is disabled: "+reason)
		} else if missingDeclaration(p.Error.Err, excluded[p.ImportPath]) == "" {
			c.addError(p.ImportPath, c.target.String(), p.Error.String())
		}
	}
	return nil
}

// report records a violation, pointing at import "C" if the package has one.
// It returns false if an exception suppressed the violation.
func (c *cgoCheck) report(pkg string, via []string, message string) bool {
	c.found[pkg] = true
	v := Violation{Rule: rule.NoCgo, Package: pkg, Via: via, Message: message}
	for i, f := range c.hidden[pkg] {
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

var (
	position   = regexp.MustCompile(`^.*?:\d+:\d+: `)
	identifier = regexp.MustCompile(`[\pL_][\pL\pN_]*`)
)

// missingDeclaration returns the first compiler message complaining about a
// name that one of the hidden files declares, or "" if there is none. This
// separates failures caused by disabling cgo from unrelated ones.
func missingDeclaration(output string, hidden []string) string {
	names := map[string]bool{}
	anyName := false
	for _, f := range hidden {
		if source.Classify(f) != source.Go {
			anyName = true // SWIG generates the declarations
			continue
		}
		for _, name := range source.Declared(f) {
			names[name] = true
		}
	}
	for line := range strings.Lines(output) {
		line = strings.TrimSpace(line)
		text := position.ReplaceAllString(line, "")
		if !strings.Contains(text, "undefined") && !strings.Contains(text, "missing method") {
			continue
		}
		if anyName ||
			slices.ContainsFunc(identifier.FindAllString(text, -1), func(id string) bool { return names[id] }) {
			return line
		}
	}
	return ""
}
