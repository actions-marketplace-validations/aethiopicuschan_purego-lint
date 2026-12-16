// Package paths relates files to directories in the presence of symbolic links.
package paths

import "path/filepath"

// Below returns the path of file relative to root, and whether file is inside
// root. Both may be reached through different symbolic links. A link in the
// last element of file is kept, so that the file keeps its name.
func Below(root, file string) (string, bool) {
	if rel, err := filepath.Rel(root, file); err == nil && filepath.IsLocal(rel) {
		return rel, true
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(file))
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(realRoot, filepath.Join(dir, filepath.Base(file)))
	return rel, err == nil && filepath.IsLocal(rel)
}
