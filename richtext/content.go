// Package richtext derives display HTML and searchable text from the same
// constrained fragment. It never copies raw attribute or element markup.
package richtext

import (
	"bytes"
	"errors"
	"html/template"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type Content struct {
	HTML template.HTML
	Text string
}

func Parse(source string) (Content, error) {
	parent := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(strings.NewReader(source), parent)
	if err != nil {
		return Content{}, err
	}
	size := min(len(source), 4096)
	w := writer{text: make([]byte, 0, size)}
	w.markup.Grow(size)
	for _, node := range nodes {
		if err := w.write(node, position{}); err != nil {
			return Content{}, err
		}
	}
	return Content{HTML: template.HTML(w.markup.String()), Text: string(chomp(w.text, 0))}, nil
}

type writer struct {
	markup strings.Builder
	text   []byte
}

// List numbering counts element siblings, even inside a non-list wrapper.
// The closest list sets the bullet and all ancestor lists set indentation.
type position struct {
	depth, lists, sibling int
	ordered               bool
}

func (p position) bullet(dst []byte) []byte {
	for i := 1; i < p.lists; i++ {
		dst = append(dst, ' ', ' ')
	}
	if p.ordered {
		return append(strconv.AppendInt(dst, int64(p.sibling), 10), '.', ' ')
	}
	return append(dst, "• "...)
}

func (w *writer) write(n *html.Node, p position) error {
	if p.depth > 100 {
		return errors.New("rich text nesting too deep")
	}
	if n.Type == html.TextNode {
		w.markup.WriteString(html.EscapeString(n.Data))
		w.text = chomp(append(w.text, n.Data...), len(w.text))
		return nil
	}
	if n.Type != html.ElementNode || n.Namespace != "" {
		return nil
	}
	var end string
	switch n.Data {
	case "a", "b", "strong", "i", "em", "s", "strike", "del", "u", "mark", "span", "code", "kbd", "sub", "sup", "blockquote", "cite":
	case "div", "pre", "tr":
		end = "\n"
	case "figcaption":
		w.text = append(w.text, '[')
		end = "]"
	case "td", "th":
		end = "\t"
	case "table", "tbody", "thead", "tfoot", "figure":
	case "ul", "ol":
		if p.lists > 0 {
			w.text = append(w.text, '\n')
		}
		p.lists++
		p.ordered = n.Data == "ol"
		end = "\n\n"
	case "p", "h1", "h2", "h3", "h4", "h5", "h6":
		end = "\n\n"
	case "li":
		w.text = p.bullet(w.text)
		end = "\n"
	case "br", "hr":
		w.markup.WriteString("<" + n.Data + ">")
		w.text = append(w.text, '\n')
		return nil
	default:
		return nil
	}
	w.startTag(n)
	start := len(w.text)
	p.depth++
	p.sibling = 1
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		before := w.markup.Len()
		if err := w.write(child, p); err != nil {
			return err
		}
		if child.Type == html.ElementNode && w.markup.Len() > before {
			p.sibling++
		}
	}
	w.markup.WriteString("</" + n.Data + ">")
	if n.Data == "blockquote" {
		w.text = quote(chomp(w.text, start), start)
	} else if end != "" {
		w.text = append(chomp(w.text, start), end...)
	}
	return nil
}

func (w *writer) startTag(n *html.Node) {
	w.markup.WriteString("<" + n.Data)
	for _, a := range n.Attr {
		if a.Namespace != "" {
			continue
		}
		if n.Data == "a" && a.Key == "href" && safeLink(a.Val) || n.Data == "pre" && a.Key == "data-language" {
			w.markup.WriteString(" " + a.Key + `="` + html.EscapeString(a.Val) + `"`)
			break
		}
	}
	w.markup.WriteString(">")
}

// Action Text chomps the children of a block, leaving earlier siblings intact.
func chomp(text []byte, start int) []byte {
	for len(text) > start && text[len(text)-1] == '\n' {
		text = text[:len(text)-1]
		if len(text) > start && text[len(text)-1] == '\r' {
			text = text[:len(text)-1]
		}
	}
	return text
}

func quote(text []byte, start int) []byte {
	body := text[start:]
	if len(bytes.TrimSpace(body)) == 0 {
		return append(text[:start], "“”"...)
	}
	// Rails tests blankness with Unicode whitespace but places quotes using
	// Ruby's ASCII whitespace class. Insert from the right to keep offsets.
	const space = " \t\n\v\f\r"
	left := len(text) - len(bytes.TrimLeft(body, space))
	right := start + len(bytes.TrimRight(body, space))
	text = slices.Insert(text, right, []byte("”")...)
	text = slices.Insert(text, left, []byte("“")...)
	return append(text, '\n', '\n')
}

func safeLink(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil
}
