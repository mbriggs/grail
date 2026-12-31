package helper

import (
	"errors"
	"html/template"
	"net/url"
	"slices"
	"strings"
)

var voidElements = []string{"area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "source", "track", "wbr"}

// Element writes one element for a helper in Go. Pairs of own attributes come
// first and a caller's options cannot repeat them. Body must be escaped HTML.
// Check any URL before passing it as an own attribute.
func Element(name string, body template.HTML, options Attrs, own ...string) (template.HTML, error) {
	if !validName(name, "", "-") || name == "script" || name == "style" {
		return "", errors.New("helper: cannot write a " + name + " element")
	}
	t := openTag(name, options, own...)
	if !slices.Contains(voidElements, name) {
		return t.wrap(name, string(body))
	}
	if body != "" {
		return "", errors.New("helper: " + name + " cannot have content")
	}
	if t.err != nil {
		return "", t.err
	}
	return trusted(t.out.String() + ">"), nil
}

// ModuleScript loads an external module. The page's Content-Security-Policy
// still decides whether it runs.
func ModuleScript(src string, options ...Attrs) (template.HTML, error) {
	if err := checkURL(src); err != nil {
		return "", err
	}
	return openTag("script", first(options), "type", "module", "src", src).wrap("script", "")
}

// TagOptions are the attributes of any element.
type TagOptions struct{ Attrs }

// ContentTag writes an element around escaped text or another helper's HTML.
func (Base) ContentTag(name string, body Content, options ...TagOptions) (template.HTML, error) {
	text, err := content(body)
	if err != nil {
		return "", err
	}
	return Element(name, trusted(text), first(options).Attrs)
}

// ContentTagBlock writes an element around the content of a do ... end block.
func (Base) ContentTagBlock(name string, options TagOptions, block Block) (template.HTML, error) {
	body, err := block()
	if err != nil {
		return "", err
	}
	return Element(name, body, options.Attrs)
}

// TurboFrameTagBlock writes a frame that Turbo can load or replace by itself.
func (Base) TurboFrameTagBlock(id string, options FrameOptions, block Block) (template.HTML, error) {
	body, err := block()
	if err != nil {
		return "", err
	}
	return frame(id, body, options)
}

// TurboFrameTag writes an empty frame, usually with a src to load.
func (Base) TurboFrameTag(id string, options ...FrameOptions) (template.HTML, error) {
	return frame(id, "", first(options))
}

// FrameOptions control when and where a frame loads.
type FrameOptions struct {
	Src, Loading string
	// Refresh: "morph" changes only what differs when the frame reloads, which
	// keeps focus and scroll.
	Refresh string
	Attrs
}

// Turbo inserts what a frame loads, so another site must never supply it.
func localURL(src string) bool {
	// Browsers drop spaces around an address before they read it.
	if strings.TrimSpace(src) != src {
		return false
	}
	parsed, err := url.Parse(src)
	return err == nil && parsed.Scheme == "" && parsed.Host == "" && !strings.HasPrefix(src, "//") && !strings.Contains(src, "\\")
}

func frame(id string, body template.HTML, o FrameOptions) (template.HTML, error) {
	if id == "" || strings.ContainsAny(id, " \t\n\f\r") {
		return "", errors.New("helper: a frame needs an ID without spaces")
	}
	own := []string{"id", id}
	if o.Src != "" {
		if !localURL(o.Src) {
			return "", errors.New("helper: a frame loads a path in this application")
		}
		own = append(own, "src", o.Src)
	}
	if o.Loading != "" {
		own = append(own, "loading", o.Loading)
	}
	if o.Refresh != "" {
		own = append(own, "refresh", o.Refresh)
	}
	return Element("turbo-frame", body, o.Attrs, own...)
}

// DomID names the element for one record, such as review_7. Use the same ID in
// the template and in the change that replaces it.
func DomID(name string, id any) string { return name + "_" + Text(id) }

// DomID names the element for one record, such as review_7.
func (Base) DomID(name string, id any) string { return DomID(name, id) }
