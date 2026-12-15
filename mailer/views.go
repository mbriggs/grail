package mailer

import (
	"errors"
	"io/fs"

	"github.com/mbriggs/grail/internal/view"
)

// Views binds the two alternatives of a mailer action to one helper and data type.
type Views[C, D any] struct {
	set   *view.Set
	plain view.Text[C, D]
	html  view.Entry[C, D]
}

// LoadViews validates name.text.grail and name.html.grail, their literal
// partials and each format's optional layouts/mailer wrapper.
func LoadViews[C, D any](files fs.FS, name string) (*Views[C, D], error) {
	v := &Views[C, D]{plain: view.Text[C, D](name + ".text.grail"), html: view.Entry[C, D](view.HTMLName(name))}
	layout := func(lookup func(string) error) (string, error) {
		const file = "layouts/mailer"
		err := lookup(file)
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return file, err
	}
	set, err := view.Load(files, view.WithLayout(v.plain, ".", layout), view.WithLayout(v.html, ".", layout))
	if err != nil {
		return nil, err
	}
	v.set = set
	return v, nil
}

// Reload publishes both alternatives together on success.
func (v *Views[C, D]) Reload(files fs.FS) error { return v.set.Reload(files) }

// Render replaces Body and HTML on a copy of msg using one snapshot.
// A failure in either format returns the zero Message.
func (v *Views[C, D]) Render(c C, data D, msg Message) (Message, error) {
	s := v.set.Snapshot()
	plain, err := v.plain.Render(s, c, data)
	if err != nil {
		return Message{}, err
	}
	html, err := v.html.Render(s, c, data)
	if err != nil {
		return Message{}, err
	}
	msg.Body, msg.HTML = plain, html
	return msg, nil
}
