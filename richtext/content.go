// Package richtext derives display HTML and searchable text from the same
// constrained fragment. It never copies raw attribute or element markup.
package richtext

import (
	"bytes"
	"errors"
	"html/template"
	"net/mail"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/internal/localpath"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type Content struct {
	HTML template.HTML
	Text string
}

type slot struct {
	label    string
	index    string
	fragment template.HTML
	kind     string
	content  template.HTML
	hasIndex bool
	retain   bool
}

type resolveSlot func(token string, at Inline) (slot, error)

// LinkPolicy opts into additional href targets. The zero value accepts
// HTTP and HTTPS links with a host and no user information.
type LinkPolicy struct {
	LocalPaths bool // root-relative paths checked like web.LocalPath
	Mailto     bool // one bare address without headers or percent escapes
}

// Parse sanitizes ordinary markup, dropping inline attachments and their children.
// Search text follows the saved HTML, including HTML5 repairs after filtering.
func Parse(source string) (Content, error) {
	return LinkPolicy{}.Parse(source)
}

// Parse sanitizes ordinary markup with this link policy.
func (p LinkPolicy) Parse(source string) (Content, error) {
	return canonical(source, func(s string) (Content, error) { return p.parse(s, nil) })
}

// Removing a node can join text runs or expose invalid nesting such
// as a list item directly inside another. Allow one tree repair after
// filtering and verify it settles. Never replay a user callback here.
func canonical(source string, pass func(string) (Content, error)) (Content, error) {
	for range 3 {
		out, err := pass(source)
		if err != nil {
			return Content{}, err
		}
		if source == string(out.HTML) {
			return out, nil
		}
		source = string(out.HTML)
	}
	return Content{}, errors.New("rich text changes on reparse")
}

func (p LinkPolicy) parse(source string, attachment resolveSlot) (Content, error) {
	return rules{links: p}.parse(source, attachment)
}

func (w *writer) parse(source string) (Content, error) {
	// Without tag or entity openers, only CR and NUL can change a
	// fragment's text during HTML tokenization. Still escape the text.
	if !strings.ContainsAny(source, "<&\r\x00") {
		// #nosec G203 -- This fast path escapes the entire text node.
		return Content{HTML: template.HTML(html.EscapeString(source)), Text: strings.TrimRight(source, "\n")}, nil
	}
	return w.parseFragment(source, 0)
}

func (w *writer) parseFragment(source string, depth int) (Content, error) {
	parent := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(strings.NewReader(source), parent)
	if err != nil {
		return Content{}, err
	}
	size := min(len(source), 4096)
	w.text = make([]byte, 0, size)
	w.markup.Grow(size)
	root := position{sibling: 1, depth: depth}
	for _, node := range nodes {
		if err := w.write(node, &root); err != nil {
			return Content{}, err
		}
	}
	// #nosec G203 -- The writer allows selected elements and escapes text and attribute values.
	return Content{HTML: template.HTML(w.markup.String()), Text: string(chomp(w.text, 0))}, nil
}

type writer struct {
	attachment resolveSlot
	markup     bytes.Buffer
	text       []byte
	preStart   int
	rules      rules
	breaks     bool // A line of preformatted text needs a tag to stay one.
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

func (w *writer) children(n *html.Node, p *position) error {
	p.depth++
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		if err := w.write(child, p); err != nil {
			return err
		}
	}
	p.depth--
	return nil
}

const maxDepth = 100

func (w *writer) write(n *html.Node, parent *position) error {
	if parent.depth > maxDepth {
		return errors.New("rich text nesting too deep")
	}
	if n.Type == html.TextNode {
		if w.breaks {
			w.markup.WriteString(strings.ReplaceAll(html.EscapeString(n.Data), "\n", "<br>"))
		} else {
			w.writeText(n.Data)
		}
		w.text = chomp(append(w.text, n.Data...), len(w.text))
		return nil
	}
	if n.Type == html.ElementNode && n.Namespace != "" {
		w.rules.report(Other)
	}
	if n.Type != html.ElementNode || n.Namespace != "" {
		return nil
	}
	switch n.Data {
	case attachmentTag:
		return w.actionText(n)
	case "figure":
		if value, ok := trixAttachment(n); ok {
			return w.figure(n, value)
		}
	}
	if w.rules.limited {
		if done, err := w.restrict(n, parent); done {
			return err
		}
	}
	switch n.Data {
	case "article", "aside", "footer", "header", "main", "nav", "section":
		// Count children in the output list so editing the saved HTML
		// preserves numbering after these wrappers disappear.
		return w.children(n, parent)
	}
	return w.writeElement(n, parent)
}

// trixAttachment is the description that Trix gives an attachment.
func trixAttachment(n *html.Node) (string, bool) {
	if n.Data == "figure" && n.Namespace == "" {
		for _, a := range n.Attr {
			if a.Namespace == "" && a.Key == "data-trix-attachment" {
				return a.Val, true
			}
		}
	}
	return "", false
}

func (w *writer) writeElement(n *html.Node, parent *position) error {
	p := *parent
	var end string
	switch n.Data {
	case "figure":
	case "a", "b", "strong", "i", "em", "s", "strike", "del", "u", "mark", "span", "code", "kbd", "sub", "sup", "blockquote", "cite":
	case "div", "pre", "tr":
		end = "\n"
	case "figcaption":
		w.text = append(w.text, '[')
		end = "]"
	case "td", "th":
		if parent.sibling > 1 {
			w.text = append(w.text, '\t')
		}
	case "table", "tbody", "thead", "tfoot":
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
		parent.sibling++
		w.markup.WriteString("<" + n.Data + ">")
		w.text = append(w.text, '\n')
		return nil
	default:
		return nil
	}
	parent.sibling++
	return w.writeContainer(n, p, end)
}

func (w *writer) writeContainer(n *html.Node, p position, end string) error {
	w.startTag(n)
	start := len(w.text)
	p.sibling = 1
	if err := w.children(n, &p); err != nil {
		return err
	}
	w.markup.WriteString("</" + n.Data + ">")
	if n.Data == "blockquote" {
		w.text = quote(chomp(w.text, start), start)
	} else if end != "" {
		w.text = append(chomp(w.text, start), end...)
	}
	return nil
}

// The HTML parser consumes one newline just after <pre>. Check the
// emitted position because filtering can remove earlier siblings.
func (w *writer) writeText(s string) {
	if w.preStart != 0 && w.markup.Len() == w.preStart && strings.HasPrefix(s, "\n") {
		w.markup.WriteByte('\n')
	}
	w.markup.WriteString(html.EscapeString(s))
}

func (w *writer) keepsAttachments() bool {
	if w.attachment != nil && (!w.rules.limited || w.rules.formats.Has(Attachments)) {
		return true
	}
	w.rules.report(Attachments)
	return false
}

// Never visit an attachment's children or reuse its presentation attributes.
func (w *writer) slot(n *html.Node, token string) error {
	if !w.keepsAttachments() {
		return nil
	}
	var at Inline
	for parent := n.Parent; parent != nil; parent = parent.Parent {
		if parent.DataAtom == atom.A {
			at.InLink = true
		}
		if parent.DataAtom == atom.Pre || parent.DataAtom == atom.Code {
			at.InCode = true
		}
	}
	value, err := w.attachment(token, at)
	if err != nil {
		return err
	}
	if value.retain {
		w.markup.WriteString(`<action-text-attachment sgid="` + html.EscapeString(token) + `"`)
		if value.kind != "" {
			w.markup.WriteString(` content-type="` + html.EscapeString(value.kind) + `"`)
		}
		if value.content != "" {
			w.markup.WriteString(` content="` + html.EscapeString(string(value.content)) + `"`)
		}
		w.markup.WriteByte('>')
	}
	if value.fragment != "" {
		w.markup.WriteString(string(value.fragment))
	} else {
		w.writeText(value.label)
	}
	if value.retain {
		w.markup.WriteString("</action-text-attachment>")
	}
	label := value.label
	if value.hasIndex {
		label = value.index
	}
	w.text = chomp(append(w.text, label...), len(w.text))
	return nil
}

func (w *writer) startTag(n *html.Node) {
	w.markup.WriteString("<" + n.Data)
	for _, a := range n.Attr {
		if a.Namespace != "" {
			continue
		}
		if n.Data == "a" && a.Key == "href" && w.rules.links.accept(a.Val) || n.Data == "pre" && a.Key == "data-language" {
			w.markup.WriteString(" " + a.Key + `="` + html.EscapeString(a.Val) + `"`)
			break
		}
	}
	w.markup.WriteString(">")
	if n.Data == "pre" {
		w.preStart = w.markup.Len()
	}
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

func (p LinkPolicy) accept(raw string) bool {
	if strings.HasPrefix(raw, "/") {
		return p.LocalPaths && localpath.Valid(raw)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Scheme == "mailto" && p.Mailto {
		// Parse the exact recipient, without URI parameters, display names
		// or encoded delimiters that a mail client might interpret later.
		if u.Opaque == "" || strings.ContainsAny(raw, "%?#") {
			return false
		}
		address, err := mail.ParseAddress(u.Opaque)
		return err == nil && address.Address == u.Opaque
	}
	return (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil
}
