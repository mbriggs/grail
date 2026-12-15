package richbody

import (
	"errors"
	"slices"
)

// Document pins each verified ID to its slot in an immutable source.
// Visibility belongs to the caller and can change between renders.
type Document struct {
	source   string
	ordinary Content
	ids      []string
}

func (Document) String() string     { return "richbody.Document[redacted]" }
func (d Document) GoString() string { return d.String() }

// ScanMany shares signature work only within one batch. Supply the
// purpose-bound verifier's Verify method. Reject a malformed page as a unit.
func ScanMany(sources []string, verify func(string) (string, error)) ([]Document, error) {
	if verify == nil {
		return nil, errors.New("richbody: missing reference verifier")
	}
	verified := make(map[string]string)
	docs := make([]Document, len(sources))
	for i, source := range sources {
		d := &docs[i]
		out, err := parse(source, func(token string) (string, bool) {
			id, ok := verified[token]
			if !ok && token != "" {
				var err error
				id, err = verify(token)
				if err != nil {
					id = ""
				}
				verified[token] = id
			}
			d.ids = append(d.ids, id)
			return "", false
		})
		if err != nil {
			return nil, err
		}
		if len(d.ids) == 0 {
			d.ordinary = out
		} else {
			d.source = source
		}
	}
	return docs, nil
}

// References preserves repetitions and leaves an empty ID at rejected slots.
func (d Document) References() []string { return slices.Clone(d.ids) }

type presentation uint8

const (
	display presentation = iota
	editor
	stored
)

func (d Document) Display(labels map[string]string, fallback string) (Content, error) {
	return d.render(labels, fallback, display)
}

func (d Document) Editor(labels map[string]string, fallback string) (Content, error) {
	return d.render(labels, fallback, editor)
}

// Stored derives search text from the saved markup. Removing a node can
// join text on either side and change where Action Text trims newlines.
// Only authorized slots survive into this pass. Keep their labels out of
// both columns and let the application choose a searchable placeholder.
func (d Document) Stored(labels map[string]string, fallback, placeholder string) (markup, text string, err error) {
	out, err := d.render(labels, fallback, stored)
	if err != nil {
		return "", "", err
	}
	markup = string(out.HTML)
	index, err := parse(markup, func(string) (string, bool) {
		return placeholder, false
	})
	if err != nil {
		return "", "", err
	}
	return markup, index.Text, nil
}

func (d Document) render(labels map[string]string, fallback string, mode presentation) (Content, error) {
	if len(d.ids) == 0 {
		return d.ordinary, nil
	}
	i := 0
	return parse(d.source, func(string) (string, bool) {
		id := d.ids[i]
		i++
		label := labels[id]
		if id == "" || label == "" {
			return fallback, false
		}
		if mode == stored {
			return "", true
		}
		return label, mode == editor
	})
}
