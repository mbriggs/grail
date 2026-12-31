package view

import (
	"errors"
	"io/fs"
)

// watch tracks the last attempt, including failed reads. A missing
// conventional layout can become the preferred layout on the next edit.
type watch struct {
	files          fs.FS
	checked        map[string]source
	report         func(error)
	rejected       error // Set until a compilation succeeds.
	recoverStartup bool
}

func LoadDevelopment(files fs.FS, report func(error), entries ...Binding) (*Set, error) {
	return load(files, &watch{report: report}, nil, entries)
}

// WatchApplication keeps a failed first compilation observable to the
// development server. Snapshot stays nil until a source edit fixes it.
func WatchApplication(files fs.FS, report func(error), entries ...Binding) (*Set, error) {
	return load(files, &watch{report: report, recoverStartup: true}, nil, entries)
}

// Serialize checks with manual reloads. Report outside the lock. Compare
// with the last attempt so a persistent syntax error is reported once.
func (s *Set) refresh() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.watch
	for name, prev := range w.checked {
		b, err := fs.ReadFile(w.files, name)
		if err == nil && prev.err == nil && string(b) == prev.text {
			continue
		}
		if errors.Is(err, fs.ErrNotExist) && errors.Is(prev.err, fs.ErrNotExist) {
			continue
		}
		checked := make(map[string]source)
		compileErr := s.compile(w.files, checked, nil)
		w.rejected = compileErr
		if compileErr == nil || len(checked) != 0 {
			w.checked = checked
		}
		return compileErr
	}
	return nil
}
