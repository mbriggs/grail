package helpers

import (
	"html/template"

	"github.com/mbriggs/grail/helper"
	"github.com/mbriggs/grail/web"
)

// PageHelper adds Campfire's own form to Grail's template helpers.
type PageHelper struct{ web.PageHelper }

// PanelFormBlock writes a form in Campfire's settings style. A template calls it as
// PanelForm(path) do |f|. Use FormTag for a form with its own look.
func (h PageHelper) PanelFormBlock(action string, options web.PlainFormOptions, body func(PanelForm) (template.HTML, error)) (template.HTML, error) {
	if options.Renderer == nil {
		options.Renderer = panelControl
	}
	return h.FormTagBlock(action, options, func(f web.FormBuilder) (template.HTML, error) {
		return body(PanelForm{FormBuilder: f, page: h})
	})
}

// PanelFieldsBlock gives the same controls to a partial inside a form. A template
// calls it as PanelFields() do |f|.
func (h PageHelper) PanelFieldsBlock(options web.FieldsOptions, body func(PanelForm) (template.HTML, error)) (template.HTML, error) {
	if options.Renderer == nil {
		options.Renderer = panelControl
	}
	return h.FieldsBlock(options, func(f web.FormBuilder) (template.HTML, error) {
		return body(PanelForm{FormBuilder: f, page: h})
	})
}

func panelControl(c web.Control) (template.HTML, error) {
	if c.IsInput() {
		c.Class = []any{"input", c.Class}
	}
	return c.HTML()
}

// PanelForm has Grail's controls and three of Campfire's own.
type PanelForm struct {
	web.FormBuilder
	page PageHelper
}

// ActorBlock puts an icon after the control in its block.
func (f PanelForm) ActorBlock(icon string, options helper.TagOptions, control helper.Block) (template.HTML, error) {
	body, err := control()
	if err != nil {
		return "", err
	}
	image, err := f.page.ImageTag(icon, web.ImageOptions{Decorative: true, Size: 24, Attrs: helper.Attrs{Class: "colorize--black"}})
	if err != nil {
		return "", err
	}
	options.Class = []any{"flex align-center gap input input--actor", options.Class}
	return helper.Element("label", body+image, options.Attrs)
}

// Switch writes a check box as a sliding switch.
func (f PanelForm) Switch(name string, options web.ChoiceOptions) (template.HTML, error) {
	options.Class = []any{"switch__input", options.Class}
	box, err := f.CheckBox(name, options)
	if err != nil {
		return "", err
	}
	return helper.Element("span", box+`<span class="switch__btn round"></span>`, helper.Attrs{Class: "switch"})
}

// Save writes the round check mark that ends each settings form.
func (f PanelForm) Save(label string) (template.HTML, error) {
	image, err := f.page.ImageTag("check.svg", web.ImageOptions{Decorative: true, Size: 20})
	if err != nil {
		return "", err
	}
	text, err := helper.Base{}.ContentTag("span", label, helper.TagOptions{Attrs: helper.Attrs{Class: "for-screen-reader"}})
	if err != nil {
		return "", err
	}
	return f.SubmitBlock(web.SubmitOptions{Attrs: helper.Attrs{Class: "btn btn--reversed center txt-large"}}, func() (template.HTML, error) {
		return image + text, nil
	})
}
