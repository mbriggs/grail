package helper

import (
	"errors"
	"html/template"
	"reflect"
	"strings"
)

// Slot is a named place in a component that a template fills with a block.
// Declare it as an exported field and yield a pointer to the component:
//
//	type ListRow struct{ Title, Trailing helper.Slot }
//
// A template writes {% row.Title do %}...{% end %}. It fails to load if the
// component has no such slot, and to render if it fills a slot twice.
type Slot struct {
	body  template.HTML
	attrs Attrs
	state slotState
}

type slotState int

const (
	slotAbsent slotState = iota
	slotFilling
	slotFilled
)

// SlotOptions are the attributes a template gives the element around a slot.
type SlotOptions struct{ Attrs }

var (
	errSlotFilled = errors.New("the slot is already filled")
	errSlotAttrs  = errors.New("helper: this slot has no element to put attributes on")
)

// FillBlock runs the block and keeps its HTML. Templates call it by the slot's
// name. A slot counts as filled while its block runs, so it cannot fill itself.
func (s *Slot) FillBlock(options SlotOptions, block Block) (template.HTML, error) {
	if s.state != slotAbsent {
		return "", errSlotFilled
	}
	s.state = slotFilling
	body, err := block()
	if err != nil {
		return "", err
	}
	*s = Slot{body: body, attrs: options.Attrs, state: slotFilled}
	return "", nil
}

// Filled reports whether the template filled the slot, even with nothing. Use it
// to decide on a fallback.
func (s Slot) Filled() bool { return s.state == slotFilled }

// Content returns the slot's HTML and the attributes the template gave it, for a
// component that writes both itself, for example with LinkTo.
func (s Slot) Content() (template.HTML, Attrs) { return s.body, s.attrs }

// Body returns the slot's HTML without an element around it. It fails if the
// template gave the slot attributes, because there is nowhere to write them.
func (s Slot) Body() (template.HTML, error) {
	if !reflect.ValueOf(s.attrs).IsZero() {
		return "", errSlotAttrs
	}
	return s.body, nil
}

// Element writes the slot inside an element. The template's attributes are added
// to the defaults. A slot that is absent or blank writes nothing.
func (s Slot) Element(name string, defaults Attrs) (template.HTML, error) {
	if Blank(s.body) {
		return "", nil
	}
	return Element(name, s.body, s.attrs.WithDefaults(defaults))
}

// Blank reports whether HTML holds only the whitespace that a browser collapses.
// A non-breaking space is content.
func Blank(html template.HTML) bool { return strings.Trim(string(html), " \t\r\n\f") == "" }
