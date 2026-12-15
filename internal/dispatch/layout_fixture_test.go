package dispatch

import (
	"github.com/mbriggs/grail/internal/view"
	"github.com/mbriggs/grail/web"
)

const NoLayout = view.NoLayout

func layout[C any](lookup func(string) error, defaultName, override string) (string, error) {
	return view.ControllerLayout[C, web.Controller](lookup, defaultName, override)
}

// HTML adds layout selection to a page binding. Fragments use a plain entry.
func HTML[C, D any](page Page[C, D], root, defaultName, override string) view.Binding {
	return view.WithLayout(page, root, func(lookup func(string) error) (string, error) {
		return layout[C](lookup, defaultName, override)
	})
}
