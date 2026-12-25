// Package ui holds components that any page can use. It ships its own templates,
// so another application could import it without copying files.
package ui

import (
	"embed"
	"errors"
	"html/template"

	"github.com/mbriggs/grail/helper"
	"github.com/mbriggs/grail/web"
)

//go:embed *.html.grail
var files embed.FS

// Components are the helpers this package adds to a page. They hold no state, so
// they also serve this package's own templates, beside Grail's helpers.
type Components struct{}

const toolbar web.View[Components, *Toolbar] = "toolbar"

// The templates are embedded and checked once, when the program starts.
var views = mustLoad(toolbar)

func mustLoad(entries ...web.ViewBinding) *web.ViewSnapshot {
	set, err := web.LoadViews(files, entries...)
	if err != nil {
		panic(err)
	}
	return set.Snapshot()
}

// Toolbar is a heading with its actions at the other end of the row.
type Toolbar struct{ Title, Actions helper.Slot }

// ToolbarOptions are the attributes of the row.
type ToolbarOptions struct{ helper.Attrs }

// ToolbarBlock is called as Toolbar do |bar|. The title is required. Each
// slot brings its own element, so neither takes attributes.
func (Components) ToolbarBlock(o ToolbarOptions, block func(*Toolbar) (template.HTML, error)) (template.HTML, error) {
	bar := &Toolbar{}
	if _, err := block(bar); err != nil {
		return "", err
	}
	if !bar.Title.Filled() {
		return "", errors.New("ui: a toolbar needs a title")
	}
	body, err := toolbar.Render(views, Components{}, bar)
	if err != nil {
		return "", err
	}
	return helper.Element("div", body, o.WithDefaults(helper.Attrs{Class: "row"}))
}
