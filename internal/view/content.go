package view

import (
	"html/template"
	"strings"
)

// Content belongs to one page render, including its partials and layout.
// Embed it only on receivers that can contribute to a page.
type Content struct {
	title    string
	sections map[string]*strings.Builder
}

// Title is usable as a statement in Go or an empty interpolation in a page.
// The layout receives plain text, even when the title resembles markup.
func (c *Content) Title(text string) string {
	c.title = text
	return ""
}

func (c *Content) PageTitle() string { return c.title }

func (c *Content) Append(name string, body func() (template.HTML, error)) (template.HTML, error) {
	return c.collect(name, false, body)
}

func (c *Content) Replace(name string, body func() (template.HTML, error)) (template.HTML, error) {
	return c.collect(name, true, body)
}

func (c *Content) collect(name string, replace bool, body func() (template.HTML, error)) (template.HTML, error) {
	part, err := body()
	if err != nil {
		return "", err
	}
	// Resolve after capture. Inner contributions have already completed.
	if c.sections == nil {
		c.sections = make(map[string]*strings.Builder)
	}
	b := c.sections[name]
	if b == nil || replace {
		b = new(strings.Builder)
		c.sections[name] = b
	}
	b.WriteString(string(part))
	return "", nil
}

func (c *Content) Section(name string) template.HTML {
	if b := c.sections[name]; b != nil {
		return template.HTML(b.String())
	}
	return ""
}
