// Package rule defines the identifiers of the checks purego-lint can perform.
package rule

// ID identifies a rule, as written in the configuration file.
type ID string

const (
	// NoCgo forbids import "C" and packages that only work when cgo is enabled.
	NoCgo ID = "no-cgo"
	// NoCSource forbids C, C++, Objective-C, Fortran and SWIG sources.
	NoCSource ID = "no-c-source"
	// NoBinaryObject forbids prebuilt .syso objects.
	NoBinaryObject ID = "no-binary-object"
	// NoAssembly forbids assembly sources.
	NoAssembly ID = "no-assembly"
	// NoUnsafe forbids importing the unsafe package.
	NoUnsafe ID = "no-unsafe"
)

// Info describes a rule.
type Info struct {
	ID          ID
	Description string
	// Default reports whether the rule is enabled when it is not configured.
	Default bool
}

var rules = []Info{
	{NoCgo, `forbid import "C" and packages that require cgo`, true},
	{NoCSource, "forbid C, C++, Objective-C, Fortran and SWIG sources", true},
	{NoBinaryObject, "forbid prebuilt .syso objects", true},
	{NoAssembly, "forbid assembly sources", false},
	{NoUnsafe, "forbid importing unsafe", false},
}

// All returns every known rule in a stable order.
func All() []Info {
	return append([]Info(nil), rules...)
}

// Lookup returns the rule with the given ID.
func Lookup(id ID) (Info, bool) {
	for _, r := range rules {
		if r.ID == id {
			return r, true
		}
	}
	return Info{}, false
}
