package view

import (
	"errors"
	"io/fs"
)

// watch tracks the last attempt, including failed reads. A missing
// conventional layout can become the preferred layout on the next edit.
type watch struct {
	files   fs.FS
	checked map[string]source
	report  func(error)
}

func LoadDevelopment(files fs.FS, report func(error), entries ...Binding) (*Set, error) {
	if report == nil {
		return nil, errors.New("view: development reload needs an error reporter")
	}
	return load(files, &watch{report: report}, entries)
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
		w.checked = make(map[string]source)
		return s.compile(w.files, w.checked)
	}
	return nil
}
