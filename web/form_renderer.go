package web

import (
	"html/template"

	"github.com/mbriggs/grail/helper"
)

// ControlRenderer decides how a form writes its controls. Change the control and
// return c.HTML() to restyle it, wrap that HTML, or write something else from the
// field. Set one for every form with RequestHelpers.WithRenderer, or for one form
// with renderer:. It changes how a field looks, never what the server accepts.
//
//	func largeInputs(c web.Control) (template.HTML, error) {
//		if c.IsInput() {
//			c.Class = []any{"input", c.Class}
//		}
//		return c.HTML()
//	}
type ControlRenderer func(c Control) (template.HTML, error)

// Control is one part of a form that is about to be written.
type Control struct {
	// Kind is the type of an input, such as text or checkbox, or one of textarea,
	// select, radio_group, label, hint, error, errors, row and submit.
	Kind string
	// Field has the name, label, stored value and error. It is empty for errors and
	// submit. Change Attrs or Body to alter the result. Kind and Field only describe it.
	Field Field
	// Choices are what a select or radio group offers, including a prompt.
	Choices []Option
	// AddedBlank reports that the first choice is a blank or prompt that Grail put
	// there, which the page did not list.
	AddedBlank bool
	// Attrs holds what the template asked for. Keep its Class when you add one.
	helper.Attrs
	// Body is the content of an element that has some, such as a button. It is
	// already escaped.
	Body template.HTML
	// Parts are what a row holds, already written. Body has them in this order, so
	// set Body to arrange them another way.
	Parts RowParts

	element string
	own     []string
	clear   bool
}

// RowParts are the pieces of a row. Hint and Error are empty when there is none.
type RowParts struct{ Label, Control, Hint, Error template.HTML }

// Attribute returns an attribute that HTML writes itself, such as name, type,
// value, checked, min or for. Use it to write a control of your own. A radio
// button's value is its choice, while Field.Value is the choice in force.
func (c Control) Attribute(name string) string {
	for i := 0; i+1 < len(c.own); i += 2 {
		if c.own[i] == name {
			return c.own[i+1]
		}
	}
	return ""
}

// Unchecked writes the hidden input that means no. A check box you write yourself
// needs it first, or clearing the box sends nothing. It is empty for other
// controls and for a check box that is one of several.
func (c Control) Unchecked() (template.HTML, error) {
	if !c.clear {
		return "", nil
	}
	// The hidden value alone would turn a disabled, checked box off.
	return helper.Element("input", "", helper.Attrs{Disabled: c.Disabled}, "type", "hidden", "name", c.Field.Name, "value", "0", "autocomplete", "off")
}

// IsInput reports whether a visitor types or chooses here, which leaves out
// check boxes, radio buttons, files, labels, messages, rows and buttons.
func (c Control) IsInput() bool {
	switch c.Kind {
	case "checkbox", "radio", "radio_group", "file", "range", "color", "label", "hint", "error", "errors", "row", "submit":
		return false
	}
	return true
}

// HTML writes the control as Grail does by default, with any changes made to it.
func (c Control) HTML() (template.HTML, error) {
	unchecked, err := c.Unchecked()
	if err != nil {
		return "", err
	}
	tag, err := helper.Element(c.element, c.Body, c.Attrs, c.own...)
	return unchecked + tag, err
}

func (b FormBuilder) write(c Control) (template.HTML, error) {
	render := b.renderer
	if render == nil {
		render = Control.HTML
	}
	out, err := render(c)
	if err != nil {
		return "", err
	}
	switch c.Kind {
	case "label", "hint", "error", "errors", "row", "submit":
		return out, nil
	}
	return b.identified(out), nil
}

func (b FormBuilder) identified(control template.HTML) template.HTML {
	control = *b.identity + control
	*b.identity = ""
	return control
}
