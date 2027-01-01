package richtext

import (
	"errors"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

// Formats is a set of what a writer can do to text. Combine them with |.
type Formats uint32

const (
	Bold      Formats = 1 << iota
	Italic            // em and i
	Underline         // u
	Strike            // s, strike and del
	Highlight         // mark
	SubSup            // sub and sup
	Links
	Headings
	Lists
	Quotes      // blockquote and cite
	Code        // code, pre and kbd
	Tables      // Without them, each cell becomes a paragraph.
	Dividers    // hr
	Attachments // Only Policy.Scan keeps them.

	// Other is only ever reported. It stands for elements that no policy allows, such as
	// a video, which are removed with their contents.
	Other

	AllFormats = Other - 1
)

var formatNames = [...]string{"bold", "italics", "underlining", "strikethrough", "highlighting", "subscript or superscript",
	"links", "headings", "lists", "quotes", "code", "tables", "dividers", "attachments", "other elements"}

// Has reports whether the set has any of these formats.
func (f Formats) Has(any Formats) bool { return f&any != 0 }

// String lists the formats in words, such as "headings, tables and links".
func (f Formats) String() string {
	var names []string
	for i, name := range formatNames {
		if f.Has(1 << i) {
			names = append(names, name)
		}
	}
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	last := len(names) - 1
	return strings.Join(names[:last], ", ") + " and " + names[last]
}

// Policy says what an editor's text may contain. The zero value allows paragraphs, with
// <p> or <div>, and line breaks. A format that isn't allowed loses its tags and keeps its words, along with the
// formats in it that are. Scripts, styles and unknown elements go with their contents.
//
// An editor's own settings can't replace this, because anyone can send a form without the
// editor.
type Policy struct {
	Formats Formats
	Links   LinkPolicy // Where links may go. Needs the format Links.
}

func (p Policy) rules(removed *Formats) (rules, error) {
	if p.Formats&^AllFormats != 0 {
		return rules{}, errors.New("richtext: the policy allows a format that doesn't exist")
	}
	if p.Links != (LinkPolicy{}) && !p.Formats.Has(Links) {
		return rules{}, errors.New("richtext: the policy says where links may go, but doesn't allow links")
	}
	return rules{links: p.Links, limited: true, formats: p.Formats, removed: removed}, nil
}

// Clean sanitizes text like Parse and applies the policy. It also returns which formats it
// removed, so that a form can say so instead of losing them silently. What an editor adds by
// itself, such as empty paragraphs and classes, isn't reported.
//
// Clean can't check attachments, so it removes them all. Use Scan to keep them.
func (p Policy) Clean(source string) (Content, Formats, error) {
	var removed Formats
	r, err := p.rules(&removed)
	if err != nil {
		return Content{}, 0, err
	}
	out, err := canonical(source, func(s string) (Content, error) { return r.parse(s, nil) })
	return out, removed, err
}

// Scan is Clean for text with attachments, if the policy allows them. It calls verify once for
// each distinct token. Return the ID it stands for, or false to remove the attachment and
// report it. Return an error if you can't tell, such as when a lookup fails. It ends the scan,
// so that a database that's away doesn't look like a forbidden attachment.
//
// The token and everything else about an attachment come from the browser. Verify that this
// person may use it here.
func (p Policy) Scan(source string, verify func(token string) (id string, ok bool, err error)) (Document, Formats, error) {
	var removed Formats
	r, err := p.rules(&removed)
	if err != nil {
		return Document{}, 0, err
	}
	if verify == nil {
		return Document{}, 0, errors.New("richtext: missing reference verifier")
	}
	checked := map[string]string{} // An empty ID is a refused token.
	var ids slotIDs
	out, err := canonical(source, func(s string) (Content, error) {
		ids = ids[:0]
		return r.parse(s, func(token string, _ Inline) (slot, error) {
			id, seen := checked[token]
			if !seen && token != "" {
				found, ok, failed := verify(token)
				if failed != nil {
					return slot{}, failed
				}
				if ok {
					id = found
				}
				checked[token] = id
			}
			if id == "" {
				removed |= Attachments
				return slot{}, nil
			}
			ids = append(ids, id)
			return slot{retain: true}, nil
		})
	})
	if err != nil {
		return Document{}, 0, err
	}
	r.removed = nil // Renders of the document start from what was kept.
	if len(ids) == 0 {
		return Document{rules: r, ordinary: out}, removed, nil
	}
	return Document{rules: r, source: string(out.HTML), ids: ids}, removed, nil
}

// rules are what one pass of the writer follows. Unlimited ones keep every known element.
type rules struct {
	removed *Formats
	links   LinkPolicy
	formats Formats
	limited bool
}

func (r rules) parse(source string, attachment resolveSlot) (Content, error) {
	w := writer{rules: r, attachment: attachment}
	return w.parse(source)
}

func (r rules) report(f Formats) {
	if r.removed != nil {
		*r.removed |= f
	}
}

// elements maps each element that Grail knows to its format, or to none for one that only
// holds text.
var elements = map[string]Formats{
	"p": 0, "div": 0, "br": 0,
	"span": plain, "figure": plain, "figcaption": plain,
	"article": plain, "aside": plain, "footer": plain, "header": plain, "main": plain, "nav": plain, "section": plain,
	"b": Bold, "strong": Bold, "i": Italic, "em": Italic, "u": Underline, "s": Strike, "strike": Strike, "del": Strike,
	"mark": Highlight, "sub": SubSup, "sup": SubSup, "a": Links,
	"h1": Headings, "h2": Headings, "h3": Headings, "h4": Headings, "h5": Headings, "h6": Headings,
	"ul": Lists, "ol": Lists, "li": Lists, "blockquote": Quotes, "cite": Quotes, "code": Code, "pre": Code, "kbd": Code,
	"table": Tables, "thead": Tables, "tbody": Tables, "tfoot": Tables, "tr": Tables, "td": Tables, "th": Tables, "hr": Dividers,
}

// plain marks an element that a limited writer unwraps without a word, since it looks the same.
const plain = Other << 1

// inline elements go into the paragraph around them. The others that Grail knows are blocks.
var inline = map[string]bool{"br": true, "span": true, "b": true, "strong": true, "i": true, "em": true, "u": true, "s": true, "strike": true,
	"del": true, "mark": true, "sub": true, "sup": true, "a": true, "cite": true, "code": true, "kbd": true, attachmentTag: true}

const attachmentTag = "action-text-attachment"

// restrict writes an element that the rules don't keep, and reports whether it did.
func (w *writer) restrict(n *html.Node, parent *position) (bool, error) {
	format, known := elements[n.Data]
	switch {
	case !known:
		if visible(n) {
			w.rules.report(Other)
		}
		return true, nil
	case format == Links && !hasHref(n):
		format = plain // It marks a place, and goes nowhere.
	case format == Links && w.rules.formats.Has(Links) && !w.linked(n):
		format = plain
	case format == 0 || w.rules.formats.Has(format):
		return false, nil
	}
	if format != plain && (format == Dividers || visible(n)) {
		w.rules.report(format)
	}
	if inline[n.Data] {
		return true, w.children(n, parent)
	}
	if n.Data == "pre" {
		defer func(breaks bool) { w.breaks = breaks }(w.breaks)
		w.breaks = true
	}
	return true, w.paragraphs(n, parent)
}

func hasHref(n *html.Node) bool {
	return slices.ContainsFunc(n.Attr, func(a html.Attribute) bool { return a.Namespace == "" && a.Key == "href" })
}

// linked reports whether a link has somewhere to go, and reports one with a forbidden address.
func (w *writer) linked(n *html.Node) bool {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == "href" {
			if w.rules.links.accept(a.Val) {
				return true
			}
			if visible(n) {
				w.rules.report(Links)
			}
			return false
		}
	}
	return false
}

// paragraphs writes the contents of a block without its tag. Each run of text gets a paragraph
// of its own, so that the words of two blocks don't run together.
func (w *writer) paragraphs(n *html.Node, parent *position) error {
	open, start, before := false, 0, 0
	end := func() {
		if open && w.markup.Len() == before+len("<p>") { // All of it was dropped.
			w.markup.Truncate(before)
			parent.sibling--
			open = false
		}
		if open {
			w.markup.WriteString("</p>")
			w.text = append(chomp(w.text, start), "\n\n"...)
			open = false
		}
	}
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		if !flows(child) {
			end()
		} else if !open && (child.Type != html.TextNode || strings.TrimSpace(child.Data) != "") {
			before = w.markup.Len()
			w.markup.WriteString("<p>")
			parent.sibling++
			open, start = true, len(w.text)
		}
		if !open && child.Type == html.TextNode {
			continue // The space between two blocks.
		}
		parent.depth++
		err := w.write(child, parent)
		parent.depth--
		if err != nil {
			return err
		}
	}
	end()
	return nil
}

// flows reports whether a node goes inside a paragraph. One that's dropped doesn't need one.
func flows(n *html.Node) bool {
	if n.Type == html.TextNode {
		return true
	}
	if _, attached := trixAttachment(n); attached {
		return true
	}
	if n.Type != html.ElementNode || n.Namespace != "" || !inline[n.Data] {
		return false
	}
	for d := range n.Descendants() {
		if _, known := elements[d.Data]; d.Type == html.ElementNode && known && !inline[d.Data] {
			return false
		}
	}
	return true
}

// hidden elements never showed in the page or editor that they came from.
var hidden = map[string]bool{"script": true, "style": true, "meta": true, "link": true, "title": true, "template": true, "noscript": true, "base": true, "wbr": true}

// media shows something without any text in it.
var media = map[string]bool{attachmentTag: true, "img": true, "picture": true, "video": true, "audio": true, "iframe": true,
	"hr": true, "embed": true, "object": true, "svg": true, "math": true, "canvas": true, "input": true, "button": true, "select": true, "textarea": true}

// visible reports whether a reader would miss an element, which nobody does an empty one.
func visible(n *html.Node) bool {
	if n.Type == html.ElementNode && hidden[n.Data] {
		return false
	}
	if n.Type == html.TextNode {
		return strings.TrimSpace(n.Data) != ""
	}
	if _, attached := trixAttachment(n); attached || media[n.Data] {
		return true
	}
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		if visible(child) {
			return true
		}
	}
	return false
}
