// Package richtext derives display HTML and searchable text from the same
// constrained fragment. It never copies raw attribute or element markup.
package richtext

import (
	"errors"
	"html/template"
	"net/url"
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
	var w writer
	for _, node := range nodes {
		if err := w.write(node, 0, 0); err != nil {
			return Content{}, err
		}
	}
	return Content{HTML: template.HTML(w.markup.String()), Text: strings.TrimRight(w.text.String(), "\n")}, nil
}

type writer struct {
	markup, text strings.Builder
}

func (w *writer) write(n *html.Node, depth, item int) error {
	if depth > 100 {
		return errors.New("rich text nesting too deep")
	}
	if n.Type == html.TextNode {
		w.markup.WriteString(html.EscapeString(n.Data))
		w.text.WriteString(n.Data)
		return nil
	}
	if n.Type != html.ElementNode || n.Namespace != "" {
		return nil
	}
	var end string
	switch n.Data {
	case "a", "b", "strong", "i", "em", "s", "strike", "del", "u", "mark", "span", "code", "kbd", "sub", "sup":
	case "div", "pre", "blockquote", "tr", "figcaption":
		end = "\n"
	case "td", "th":
		end = "\t"
	case "table", "tbody", "thead", "tfoot", "figure":
	case "ul", "ol", "p", "h1", "h2", "h3", "h4", "h5", "h6":
		end = "\n\n"
	case "li":
		end = "\n"
		if n.Parent != nil && n.Parent.Data == "ol" {
			w.text.WriteString(strconv.Itoa(item) + ". ")
		} else {
			w.text.WriteString("• ")
		}
	case "br", "hr":
		w.markup.WriteString("<" + n.Data + ">")
		w.text.WriteByte('\n')
		return nil
	default:
		return nil
	}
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
	position := 0
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && child.Data == "li" {
			position++
		}
		if err := w.write(child, depth+1, position); err != nil {
			return err
		}
	}
	w.markup.WriteString("</" + n.Data + ">")
	w.text.WriteString(end)
	return nil
}

func safeLink(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil
}
