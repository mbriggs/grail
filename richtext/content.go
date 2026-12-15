// Package richtext derives display HTML and searchable text from the same
// constrained fragment. It never copies raw attribute or element markup.
package richtext

import (
	"html/template"

	"grail/internal/richbody"
)

type Content struct {
	HTML template.HTML
	Text string
}

func Parse(source string) (Content, error) {
	body, err := richbody.Parse(source, nil)
	return Content(body), err
}
