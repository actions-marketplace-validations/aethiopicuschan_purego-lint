package lint

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"go/ast"
	"go/token"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/aethiopicuschan/purego-lint/internal/golist"
	"github.com/aethiopicuschan/purego-lint/internal/paths"
	"github.com/aethiopicuschan/purego-lint/internal/source"
	"github.com/aethiopicuschan/purego-lint/pkg/config"
	"github.com/aethiopicuschan/purego-lint/pkg/rule"
)

// cgoCheck finds code that cannot be built when cgo is disabled. The go command
// hides files that need cgo in that case, so the check compares what it lists
// with cgo enabled and disabled.
//
// A hidden file is a problem if the build needs it. Type-checking with cgo
// enabled tells which files use its declarations, and type-checking with cgo
// disabled tells whether the build really fails.
//
// Files can be accepted, which means that they are allowed to need cgo by an
// exclude, an exception or an ignore comment. If the build needs an accepted
// file, the check goes on with what that file needs.
type cgoCheck struct {
	*linter
	target config.Target
	off    *graph // packages with cgo disabled
	on     *graph // packages with cgo enabled
	// built extends off by packages that only accepted files import.
	built *graph

	// hidden and assembly map import paths to the Go and SWIG files, and to the
	// assembly files, that are only built with cgo.
	hidden, assembly map[string][]string
	owner            map[string]string // import paths of these files
	accepted         map[string]bool   // which of these files are accepted

	sources  *sources
	refs     map[string][]reference     // uses of hidden declarations, by file
	names    map[string][]string        // what hidden files declare
	provided map[string]map[string]bool // what visible files declare, by package
	// missing holds the type errors that only occur with cgo disabled.
	missing map[string][]typeError
	// undefined holds undefined names that SWIG files could declare.
	undefined map[string][]typeError

	visited map[string]bool // packages
	needed  map[string]bool // hidden files that have been reported or followed
	// affected lists the packages that are known to need a hidden file.
	affected map[string]bool

	// found collects the import paths of packages without any Go file.
	found map[string]bool
	// inUse and added list the packages with accepted files that the build
	// needs, and the packages that only these files import.
	inUse, added []string
	// unmatched holds the pattern warnings of the listing with cgo enabled.
	unmatched []string
}

// reference is the use of a declaration in a hidden file.
type reference struct {
	pos  token.Pos
	file string // declares the name
	name string
	text string // the name as shown to the user
}

func (c *cgoCheck) run(ctx context.Context) error {
	if err := c.load(ctx); err != nil {
		return err
	}
	if c.cfg.Enabled(rule.NoCgo) && len(c.owner) > 0 {
		c.checkTypes()
	}
	for _, p := range c.off.order {
		c.visit(p.ImportPath)
	}
	for _, p := range c.on.order {
		if !p.DepOnly {
			c.visit(p.ImportPath) // wildcards do not match packages without Go files
		}
	}
	if c.cfg.Enabled(rule.NoCgo) {
		c.checkRemaining()
	}
	c.inspectAccepted()
	return ctx.Err()
}

// load lists the packages and finds the hidden files.
func (c *cgoCheck) load(ctx context.Context) error {
	withCgo := env(c.target)
	withCgo.Cgo = true
	pkgs, unmatched, err := golist.List(ctx, c.dir, withCgo, c.patterns)
	if err != nil {
		return err
	}
	c.on, c.built, c.unmatched = newGraph(pkgs), c.off, unmatched
	c.hidden, c.assembly = map[string][]string{}, map[string][]string{}
	c.owner, c.accepted = map[string]string{}, map[string]bool{}
	c.visited, c.needed, c.affected = map[string]bool{}, map[string]bool{}, map[string]bool{}
	c.provided = map[string]map[string]bool{}

	var rest []string
	for _, p := range c.on.order {
		if c.off.pkgs[p.ImportPath] != nil || !p.DepOnly {
			c.compare(p)
		} else {
			rest = append(rest, p.ImportPath)
		}
	}
	// The remaining packages only matter if an accepted file imports them.
	if len(rest) == 0 || len(c.accepted) == 0 {
		return nil
	}
	pkgs, _, err = golist.List(ctx, c.dir, env(c.target), rest)
	if err != nil {
		return err
	}
	var all []*golist.Package
	for _, p := range c.off.all {
		all = append(all, p)
	}
	for _, p := range pkgs {
		if c.off.all[p.ImportPath] == nil {
			p.DepOnly = true
			all = append(all, p)
		}
	}
	slices.SortFunc(all, func(a, b *golist.Package) int { return cmp.Compare(a.ImportPath, b.ImportPath) })
	c.built = newGraph(all)
	for _, path := range rest {
		c.compare(c.on.pkgs[path])
	}
	return nil
}

// compare records the files of p that are only built with cgo.
func (c *cgoCheck) compare(p *golist.Package) {
	var visible, assembly []string
	if b := c.built.pkgs[p.ImportPath]; b != nil {
		visible, assembly = join(b.Dir, b.GoFiles), join(b.Dir, b.SFiles)
	}
	add := func(m map[string][]string, f string) {
		m[p.ImportPath] = append(m[p.ImportPath], f)
		c.owner[f] = p.ImportPath
		if c.accepts(p, f) {
			c.accepted[f] = true
		}
	}
	for _, f := range join(p.Dir, p.CgoFiles, p.GoFiles, p.SwigFiles, p.SwigCXXFiles) {
		if !slices.Contains(visible, f) {
			add(c.hidden, f)
		}
	}
	for _, f := range join(p.Dir, p.SFiles) {
		if !slices.Contains(assembly, f) {
			add(c.assembly, f)
		}
	}
}

// accepts reports whether a file is allowed to need cgo.
func (c *cgoCheck) accepts(p *golist.Package, file string) bool {
	if c.cfg.Exclude.MatchesPackage(p.ImportPath) || c.excludesFile(file) {
		return true
	}
	if slices.ContainsFunc(c.cfg.Exceptions, func(e config.Exception) bool { return e.Matches(rule.NoCgo, p.ImportPath) }) {
		return true
	}
	if !c.on.honorsComments(p) || source.Classify(file) != source.Go {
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

// checkTypes type-checks the packages that depend on hidden files, with cgo
// enabled and disabled.
func (c *cgoCheck) checkTypes() {
	relevant := map[string]bool{}
	for _, g := range []*graph{c.on, c.built} {
		for _, p := range g.order {
			if !relevant[p.ImportPath] {
				relevant[p.ImportPath] = slices.ContainsFunc(g.reachable(p), func(dep *golist.Package) bool {
					return len(c.hidden[dep.ImportPath]) > 0
				})
			}
		}
	}
	c.sources = newSources()
	check := func(g *graph) *typeChecker {
		checker := newTypeChecker(c.sources, c.target.GOARCH, func(path string) *checkInput {
			p := g.all[path]
			// Packages without visible files are handled as a whole. Provide them
			// anyway, because missing types would hide other errors.
			if on := c.on.all[path]; on != nil && (p == nil || len(p.GoFiles) == 0) {
				p = on
			}
			if p == nil {
				return nil
			}
			return &checkInput{
				files:    join(p.Dir, p.GoFiles, p.CgoFiles),
				resolve:  p.ImportMap,
				full:     relevant[path],
				standard: p.Standard,
			}
		})
		for _, p := range g.order {
			if relevant[p.ImportPath] {
				_, _ = checker.check(p.ImportPath) // errors are in checker.errors
			}
		}
		return checker
	}
	on, off := check(c.on), check(c.built)

	// Index the hidden declarations and their uses.
	c.names = map[string][]string{}
	declarations := map[token.Pos]string{}
	for _, files := range c.hidden {
		for _, f := range goFiles(files) {
			if tree := c.sources.parse(f, true); tree != nil {
				for pos, name := range declared(tree) {
					declarations[pos] = name
					c.names[f] = append(c.names[f], name)
				}
				slices.Sort(c.names[f])
			}
		}
	}
	c.refs = map[string][]reference{}
	for path, uses := range on.uses {
		for id, obj := range uses {
			name, ok := declarations[obj.Pos()]
			if !ok {
				continue
			}
			from, to := c.sources.name(id.Pos()), c.sources.name(obj.Pos())
			if from == to {
				continue
			}
			text := name
			if c.owner[to] != path {
				text = obj.Pkg().Name() + "." + name
			}
			c.refs[from] = append(c.refs[from], reference{id.Pos(), to, name, "undefined: " + text})
		}
	}
	for _, refs := range c.refs {
		slices.SortFunc(refs, func(a, b reference) int { return cmp.Compare(a.pos, b.pos) })
	}

	// Errors that also occur with cgo enabled are not caused by disabling it.
	c.missing, c.undefined = map[string][]typeError{}, map[string][]typeError{}
	for path, errs := range off.errors {
		if p := c.built.pkgs[path]; p == nil || p.Error != nil {
			continue
		}
		for _, e := range errs {
			if !slices.Contains(on.errors[path], e) {
				c.missing[path] = append(c.missing[path], e)
			} else if undefinedName.MatchString(e.message) {
				c.undefined[path] = append(c.undefined[path], e)
			}
		}
	}
}

// visit checks a package that is part of the build.
func (c *cgoCheck) visit(path string) {
	if c.visited[path] {
		return
	}
	c.visited[path] = true
	p, hidden := c.built.pkgs[path], c.hidden[path]
	if p == nil || len(p.GoFiles) == 0 {
		g := c.graphOf(path)
		if g == nil || len(hidden) == 0 {
			return
		}
		if !slices.ContainsFunc(hidden, func(f string) bool { return !c.accepted[f] }) {
			c.found[path] = true
			c.use(path, hidden...)
		} else if c.cfg.Enabled(rule.NoCgo) && c.inspects(g, g.pkgs[path]) {
			c.found[path] = true
			c.report(path, hidden, "package has no Go files when cgo is disabled")
		}
		return
	}
	if c.off.pkgs[path] == nil {
		c.added = append(c.added, path)
		for _, dep := range c.built.imports(p) {
			c.visit(dep.ImportPath)
		}
	}
	excluded := c.cfg.Exclude.MatchesPackage(path)
	if !c.cfg.Enabled(rule.NoCgo) || !excluded && !c.inspects(c.built, p) {
		return
	}
	// A package can have another way to provide a name, for example by embedding,
	// so only trust the references if the build fails.
	if c.broken(p) {
		for _, f := range join(p.Dir, p.GoFiles) {
			c.follow(path, f)
		}
	}
	if excluded {
		return
	}
	c.checkRuntimeCgo(p)
	if len(hidden) > 0 || len(c.assembly[path]) > 0 {
		c.checkMain(p)
		c.checkBodies(p)
	}
}

// graphOf returns the graph describing how a package gets into the build.
func (c *cgoCheck) graphOf(path string) *graph {
	for _, g := range []*graph{c.off, c.built, c.on} {
		if g.pkgs[path] != nil {
			return g
		}
	}
	return nil
}

// broken reports whether p or a package it imports does not type-check only
// because cgo is disabled.
func (c *cgoCheck) broken(p *golist.Package) bool {
	return slices.ContainsFunc(c.built.reachable(p), func(dep *golist.Package) bool {
		return len(c.missing[dep.ImportPath]) > 0 || len(dep.GoFiles) == 0
	})
}

// follow handles the hidden files that a file in the package at path needs.
func (c *cgoCheck) follow(path, file string) {
	excluded := c.cfg.Exclude.MatchesPackage(path) || c.excludesFile(file)
	for _, ref := range c.refs[file] {
		// What excluded code needs is not reported, but still has to be known to
		// find the packages it brings into the build.
		if excluded && !c.accepted[ref.file] {
			continue
		}
		owner := c.owner[ref.file]
		// Packages without visible files are handled when they are visited.
		if p := c.built.pkgs[owner]; p != nil && len(p.GoFiles) > 0 && !c.provides(p, ref.name) {
			c.need(ref.file, path, ref.pos, ref.text)
		}
	}
}

// provides reports whether the visible files of p declare a name.
func (c *cgoCheck) provides(p *golist.Package, name string) bool {
	names, ok := c.provided[p.ImportPath]
	if !ok {
		names = map[string]bool{}
		for _, f := range join(p.Dir, p.GoFiles) {
			if tree := c.sources.parse(f, true); tree != nil {
				for _, n := range declared(tree) {
					names[n] = true
				}
			}
		}
		c.provided[p.ImportPath] = names
	}
	return names[name]
}

// need handles a hidden file that is needed at pos in the package at path.
func (c *cgoCheck) need(file, path string, pos token.Pos, message string) {
	c.affected[path] = true
	owner := c.owner[file]
	if c.accepted[file] {
		c.use(owner, file)
		return
	}
	g := c.graphOf(owner)
	if !c.inspects(g, g.pkgs[owner]) {
		// Nothing is reported in that package, but this one is affected.
		if key := path + "\n" + file; !c.needed[key] {
			c.needed[key] = true
			c.reportAt(path, pos, message)
		}
		return
	}
	if c.needed[file] {
		return
	}
	c.needed[file] = true
	prefix := "package does not compile when cgo is disabled: "
	if owner != path {
		prefix = "file is not built when cgo is disabled, but another package needs it: "
	}
	c.report(owner, []string{file}, prefix+c.location(pos)+": "+message)
}

// use records that the build needs accepted files, and checks what they need.
func (c *cgoCheck) use(path string, files ...string) {
	c.excepted(rule.NoCgo, path) // the exception, if any, is used
	if !slices.Contains(c.inUse, path) {
		c.inUse = append(c.inUse, path)
	}
	for _, f := range files {
		if c.needed[f] {
			continue
		}
		c.needed[f] = true
		if source.Classify(f) != source.Go {
			continue
		}
		c.follow(path, f)
		imports, _ := source.Imports(f)
		for _, i := range imports {
			dep := i.Path
			if mapped, ok := c.on.pkgs[path].ImportMap[dep]; ok {
				dep = mapped
			}
			if c.graphOf(dep) != nil {
				c.visit(dep)
			}
		}
	}
}

// checkRuntimeCgo reports imports of runtime/cgo, which compile without cgo but
// do not link.
func (c *cgoCheck) checkRuntimeCgo(p *golist.Package) {
	if !slices.Contains(p.Imports, "runtime/cgo") {
		return
	}
	for _, f := range join(p.Dir, p.GoFiles) {
		if c.excludesFile(f) {
			continue
		}
		imports, _ := source.Imports(f)
		for _, i := range imports {
			if i.Path == "runtime/cgo" && (!c.built.honorsComments(p) || !i.Ignore.Matches(string(rule.NoCgo))) {
				c.add(Violation{
					Rule: rule.NoCgo, Package: p.ImportPath, Via: c.built.via(p.ImportPath),
					File: f, Line: i.Pos.Line, Column: i.Pos.Column,
					Message: `import "runtime/cgo" requires cgo`,
				}, c.target.String())
			}
		}
	}
}

// checkMain reports commands whose main function is in a hidden file. The type
// checker does not require a main function.
func (c *cgoCheck) checkMain(p *golist.Package) {
	if p.Name != "main" || c.provides(p, "main") {
		return
	}
	for _, f := range c.hidden[p.ImportPath] {
		if slices.Contains(c.names[f], "main") {
			tree := c.sources.parse(join(p.Dir, p.GoFiles)[0], true)
			if tree != nil {
				c.need(f, p.ImportPath, tree.Package, "function main is undeclared in the main package")
			}
			return
		}
	}
}

// checkBodies reports functions whose assembly is only built with cgo. The
// compiler accepts functions without a body if there is any assembly or cgo.
func (c *cgoCheck) checkBodies(p *golist.Package) {
	causes := slices.Concat(c.assembly[p.ImportPath], c.hidden[p.ImportPath])
	if len(p.SFiles) > 0 || len(c.on.pkgs[p.ImportPath].SFiles)+len(c.on.pkgs[p.ImportPath].CgoFiles) == 0 {
		return
	}
	if c.sources == nil {
		c.sources = newSources()
	}
	for _, name := range join(p.Dir, p.GoFiles) {
		tree := c.sources.parse(name, true)
		if tree == nil || c.excludesFile(name) {
			continue
		}
		for _, d := range tree.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Body == nil && !linknamed(name, fn.Name.Name) {
				c.need(causes[0], p.ImportPath, fn.Name.Pos(), "missing function body")
				return
			}
		}
	}
}

// linknamed reports whether a linkname directive provides a function.
func linknamed(file, function string) bool {
	src, _ := os.ReadFile(file)
	for line := range bytes.Lines(src) {
		if f := strings.Fields(string(line)); len(f) > 1 && f[0] == "//go:linkname" && f[1] == function {
			return true
		}
	}
	return false
}

var (
	undefinedName = regexp.MustCompile(`^undefined: (?:([\pL_][\pL\pN_]*)\.)?[\pL_][\pL\pN_]*`)
	missingMethod = regexp.MustCompile(`missing method ([\pL_][\pL\pN_]*)`)
	identifier    = regexp.MustCompile(`[\pL_][\pL\pN_]*`)
)

// checkRemaining handles type errors that are not explained by a reference.
func (c *cgoCheck) checkRemaining() {
	for _, p := range c.built.order {
		path := p.ImportPath
		if !c.visited[path] || len(p.GoFiles) == 0 || !c.inspects(c.built, p) {
			continue
		}
		deps := c.built.reachable(p)
		for _, e := range c.undefined[path] {
			if f := c.findSwig(deps, path, undefinedName.FindStringSubmatch(e.message)[1]); f != "" && !c.excludesFile(c.sources.name(e.pos)) {
				c.need(f, path, e.pos, e.message)
			}
		}
		for _, e := range c.missing[path] {
			if c.excludesFile(c.sources.name(e.pos)) {
				continue
			}
			// Types implement interfaces without referring to the methods.
			if m := missingMethod.FindStringSubmatch(e.message); m != nil {
				if f := c.findMethod(deps, m[1], e.message); f != "" {
					c.need(f, path, e.pos, strings.TrimSpace(e.message))
					continue
				}
			}
			explained := slices.ContainsFunc(deps, func(dep *golist.Package) bool {
				return c.affected[dep.ImportPath] || len(dep.GoFiles) == 0
			})
			// Failed and unused imports are consequences of other problems, and
			// lines starting with a tab continue the previous message.
			if explained || strings.HasPrefix(e.message, "could not import") || strings.HasPrefix(e.message, "\t") ||
				strings.Contains(e.message, "imported") && strings.HasSuffix(e.message, "and not used") {
				continue
			}
			// The declarations differ depending on whether cgo is enabled.
			allAccepted := true
			for _, dep := range deps {
				for _, f := range c.hidden[dep.ImportPath] {
					if c.accepted[f] {
						c.excepted(rule.NoCgo, dep.ImportPath)
					} else {
						allAccepted = false
					}
				}
			}
			if !allAccepted {
				c.reportAt(path, e.pos, e.message)
			}
			break
		}
	}
}

// findSwig returns a hidden SWIG file that could declare a name, given the
// package qualifying it, or "" for the package at path itself.
func (c *cgoCheck) findSwig(deps []*golist.Package, path, qualifier string) string {
	for _, dep := range deps {
		if qualifier == "" && dep.ImportPath != path || qualifier != "" && dep.Name != qualifier {
			continue
		}
		for _, f := range c.hidden[dep.ImportPath] {
			if source.Classify(f) != source.Go {
				return f
			}
		}
	}
	return ""
}

// findMethod returns the hidden file declaring a method that is missing
// according to a message, preferably of a type the message mentions.
func (c *cgoCheck) findMethod(deps []*golist.Package, method, message string) string {
	words := identifier.FindAllString(message, -1)
	fallback := ""
	for _, dep := range deps {
		for _, f := range c.hidden[dep.ImportPath] {
			for _, name := range c.names[f] {
				typ, m, ok := strings.Cut(name, ".")
				if !ok || m != method || c.provides(dep, name) {
					continue
				}
				if slices.Contains(words, typ) {
					return f
				}
				fallback = cmp.Or(fallback, f)
			}
		}
	}
	return fallback
}

// inspectAccepted applies the other rules to accepted files that the build
// needs, and to the packages that only they import.
func (c *cgoCheck) inspectAccepted() {
	for _, path := range c.inUse {
		g, p := c.graphOf(path), c.on.pkgs[path]
		if !c.inspects(g, g.pkgs[path]) {
			continue
		}
		// Files that are part of the build anyway are inspected elsewhere, and
		// hidden files that are not accepted are reported if they are needed.
		var skip []string
		if b := c.built.pkgs[path]; b != nil {
			skip = join(b.Dir, b.GoFiles, b.SFiles, b.SysoFiles)
		}
		for _, f := range c.hidden[path] {
			if !c.accepted[f] {
				skip = append(skip, f)
			}
		}
		c.checkPackage(g, p, c.target, skip)
	}
	for _, path := range c.added {
		if p := c.built.pkgs[path]; c.inspects(c.built, p) {
			c.checkPackage(c.on, p, c.target, nil)
		}
	}
}

func goFiles(files []string) []string {
	var list []string
	for _, f := range files {
		if source.Classify(f) == source.Go {
			list = append(list, f)
		}
	}
	return list
}

// location formats a position relative to the working directory.
func (c *cgoCheck) location(pos token.Pos) string {
	p := c.sources.fset.PositionFor(pos, false)
	if rel, ok := paths.Below(c.dir, p.Filename); ok {
		p.Filename = rel
	}
	return fmt.Sprintf("%s:%d:%d", p.Filename, p.Line, p.Column)
}

// report records a violation caused by hidden files. It points at import "C" in
// the first file that has one.
func (c *cgoCheck) report(path string, files []string, message string) {
	v := Violation{Rule: rule.NoCgo, Package: path, Via: c.graphOf(path).via(path), File: files[0], Message: message}
	for _, f := range goFiles(files) {
		imports, _ := source.Imports(f)
		if j := slices.IndexFunc(imports, func(i source.Import) bool { return i.Path == "C" }); j >= 0 {
			v.File, v.Line, v.Column = f, imports[j].Pos.Line, imports[j].Pos.Column
			break
		}
	}
	c.add(v, c.target.String())
}

// reportAt records a violation at the code that does not compile.
func (c *cgoCheck) reportAt(path string, pos token.Pos, message string) {
	g, p := c.graphOf(path), c.sources.fset.PositionFor(pos, false)
	if g.honorsComments(g.pkgs[path]) && source.Ignores(p.Filename)[p.Line].Matches(string(rule.NoCgo)) {
		return
	}
	c.add(Violation{
		Rule: rule.NoCgo, Package: path, Via: g.via(path),
		File: p.Filename, Line: p.Line, Column: p.Column,
		Message: "package does not compile when cgo is disabled: " + message,
	}, c.target.String())
}
