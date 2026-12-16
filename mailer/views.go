package mailer

import (
	"errors"
	"io/fs"
	"strings"

	"github.com/mbriggs/grail/internal/view"
)

// Views binds the selected mail formats to one helper and data type.
type Views[C, D any] struct {
	set   *view.Set
	plain view.Text[C, D]
	html  view.Entry[C, D]
}

// ViewHandler translates trusted .text or .html template sources to Grail.
type ViewHandler = view.Handler

// LoadViews requires both alternatives for an action such as "user_mailer/welcome".
// Pass the complete .text.grail or .html.grail filename for a single part.
// Each format validates its own partials and optional layouts/mailer wrapper.
func LoadViews[C, D any](files fs.FS, name string, handlers ...ViewHandler) (*Views[C, D], error) {
	v := new(Views[C, D])
	switch {
	case strings.HasSuffix(name, ".text.grail"):
		v.plain = view.Text[C, D](name)
	case strings.HasSuffix(name, ".html.grail"):
		v.html = view.Entry[C, D](name)
	default:
		v.plain = view.Text[C, D](name + ".text.grail")
		v.html = view.Entry[C, D](view.HTMLName(name))
	}
	layout := func(lookup func(string) error) (string, error) {
		const file = "layouts/mailer"
		err := lookup(file)
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return file, err
	}
	var entries []view.Binding
	for _, h := range handlers {
		entries = append(entries, h)
	}
	if v.plain != "" {
		entries = append(entries, view.WithLayout(v.plain, ".", layout))
	}
	if v.html != "" {
		entries = append(entries, view.WithLayout(v.html, ".", layout))
	}
	set, err := view.Load(files, entries...)
	if err != nil {
		return nil, err
	}
	v.set = set
	return v, nil
}

// Reload publishes the original selection together on success.
func (v *Views[C, D]) Reload(files fs.FS) error { return v.set.Reload(files) }

// Render replaces Body and HTML on a copy of msg using one snapshot.
// A failed or empty selected part returns the zero Message.
func (v *Views[C, D]) Render(c C, data D, msg Message) (Message, error) {
	s := v.set.Snapshot()
	msg.Body, msg.HTML = "", ""
	var err error
	if v.plain != "" {
		msg.Body, err = v.plain.Render(s, c, data)
		if err != nil {
			return Message{}, err
		}
		if msg.Body == "" {
			return Message{}, errors.New("mailer: empty text view " + string(v.plain))
		}
	}
	if v.html != "" {
		msg.HTML, err = v.html.Render(s, c, data)
		if err != nil {
			return Message{}, err
		}
		if msg.HTML == "" {
			return Message{}, errors.New("mailer: empty HTML view " + string(v.html))
		}
	}
	return msg, nil
}
