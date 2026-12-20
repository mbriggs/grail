package lint

import (
	"os"
	"path/filepath"
)

// ControllerRoots caches the nearest application's controller directory, stopping at go.mod
// so that a nested module can choose its own layout.
type ControllerRoots map[string]string

func (roots ControllerRoots) Lookup(dir string) string {
	if path, ok := roots[dir]; ok {
		return path
	}
	path := filepath.Join(dir, "web/controllers")
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		roots[dir] = path + string(filepath.Separator)
	} else if _, err := os.Stat(filepath.Join(dir, "go.mod")); os.IsNotExist(err) && dir != filepath.Dir(dir) {
		roots[dir] = roots.Lookup(filepath.Dir(dir))
	} else {
		roots[dir] = ""
	}
	return roots[dir]
}
