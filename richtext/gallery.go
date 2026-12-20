package richtext

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"html/template"
	"iter"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// ErrGallery reports invalid gallery markup or figure attributes.
var ErrGallery = errors.New("richtext: invalid gallery")

// GalleryEditorLimit leaves room for editor previews and duplicate captions.
// Apply any smaller storage limit to the canonical result of VerifiedGallery.Stored.
const GalleryEditorLimit = 512 << 10

// Preview supplies fresh, authorized metadata for one verified token.
// Use only a trusted, application-generated image URL. A missing preview
// hides every occurrence of that token and its captions.
type Preview struct {
	URL      string `json:"url,omitempty"`
	Filename string `json:"filename,omitempty"`
	Media    string `json:"contentType,omitempty"`
}

type figure struct{ token, caption string }

type figureAttrs struct {
	Caption      string `json:"caption"`
	Presentation string `json:"presentation"`
}

// GalleryFigure creates one Trix figure for a server-issued token.
// Wrap adjacent figures in a div before inserting them into a document.
func GalleryFigure(token, caption string) (string, error) {
	return (figure{token, caption}).markup(Preview{})
}

func (f figure) valid() bool {
	return f.token != "" && len(f.token) <= GalleryEditorLimit && len(f.caption) <= 1024 && utf8.ValidString(f.caption) &&
		utf8.ValidString(f.token) && !strings.ContainsRune(f.caption, 0) && !strings.ContainsRune(f.token, 0)
}

func (f figure) markup(preview Preview) (string, error) {
	if !f.valid() {
		return "", ErrGallery
	}
	attrs, err := json.Marshal(figureAttrs{f.caption, "gallery"})
	if err != nil {
		return "", err
	}
	ref, err := json.Marshal(struct {
		Preview
		Token string `json:"sgid"`
	}{preview, f.token})
	if err != nil {
		return "", err
	}
	return `<figure data-trix-attachment="` + html.EscapeString(string(ref)) + `" data-trix-attributes="` + html.EscapeString(string(attrs)) + `"></figure>`, nil
}

// Gallery is a sanitized Trix document with unverified figure tokens.
// It retains order, duplicate positions and the link policy used at parse time.
type Gallery struct {
	blocks []galleryBlock
	items  []figure
	links  LinkPolicy
}

// Keep one flat list for authorization and the original ranges for display.
// Each block holds sanitized prose, nested blocks or a range of figures.
type galleryBlock struct {
	prose      string
	tag        string
	children   []galleryBlock
	first, end int
}

func (Gallery) String() string       { return "richtext.Gallery[redacted]" }
func (doc Gallery) GoString() string { return doc.String() }

// ParseGallery accepts groups of up to 32 figures in total. Each group
// must be in its own div. Only the token and caption survive the parse.
// Bound the request body before parsing and verify tokens before use.
func (p LinkPolicy) ParseGallery(source string) (Gallery, error) {
	doc := Gallery{links: p}
	if len(source) > GalleryEditorLimit || !utf8.ValidString(source) || strings.ContainsRune(source, 0) {
		return doc, ErrGallery
	}
	nodes, err := html.ParseFragment(strings.NewReader(strings.TrimSpace(source)), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	if err != nil {
		return doc, err
	}
	doc.blocks, err = doc.parseBlocks(slices.Values(nodes), 0)
	if err != nil {
		return Gallery{}, err
	}
	return doc, nil
}

// Sanitize runs independently so no prose tag spans a trusted preview.
func (doc *Gallery) parseBlocks(nodes iter.Seq[*html.Node], depth int) ([]galleryBlock, error) {
	if depth > maxDepth {
		return nil, ErrGallery
	}
	var blocks []galleryBlock
	var prose strings.Builder
	flush := func() error {
		if prose.Len() == 0 {
			return nil
		}
		content, err := canonical(prose.String(), func(s string) (Content, error) {
			w := writer{links: doc.links}
			return w.parseFragment(s, depth)
		})
		if err != nil {
			return err
		}
		blocks = append(blocks, galleryBlock{prose: string(content.HTML)})
		prose.Reset()
		return nil
	}
	for n := range nodes {
		if !hasFigure(n) {
			if err := html.Render(&prose, n); err != nil {
				return nil, err
			}
			continue
		}
		if err := flush(); err != nil {
			return nil, err
		}
		block, err := doc.parseBlock(n, depth)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, block)
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return blocks, nil
}

func (doc *Gallery) parseBlock(n *html.Node, depth int) (galleryBlock, error) {
	if n.Namespace != "" || (n.DataAtom != atom.Div && n.DataAtom != atom.Blockquote) {
		return galleryBlock{}, ErrGallery
	}
	block := galleryBlock{tag: n.Data}
	if n.DataAtom == atom.Div {
		for child := range n.ChildNodes() {
			if child.DataAtom != atom.Figure {
				continue
			}
			// Display adds a figure, a figcaption and its text under this div.
			if depth+3 > maxDepth {
				return galleryBlock{}, ErrGallery
			}
			items, err := galleryFigures(n)
			if err != nil || len(doc.items)+len(items) > 32 {
				return galleryBlock{}, ErrGallery
			}
			block.first = len(doc.items)
			doc.items = append(doc.items, items...)
			block.end = len(doc.items)
			return block, nil
		}
	}
	children, err := doc.parseBlocks(n.ChildNodes(), depth+1)
	block.children = children
	return block, err
}

func hasFigure(n *html.Node) bool {
	for node := range n.Descendants() {
		if node.DataAtom == atom.Figure {
			return true
		}
	}
	return n.DataAtom == atom.Figure
}

func galleryFigures(group *html.Node) ([]figure, error) {
	var items []figure
	for n := group.FirstChild; n != nil; n = n.NextSibling {
		if n.Type == html.TextNode && strings.Trim(n.Data, " \n\r\t\f") == "" {
			continue
		}
		if n.DataAtom != atom.Figure || n.Namespace != "" || len(items) >= 32 {
			return nil, ErrGallery
		}
		item, err := parseFigure(n)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

func parseFigure(n *html.Node) (figure, error) {
	var item figure
	var attrs figureAttrs
	for _, a := range n.Attr {
		switch a.Key {
		case "data-trix-attachment":
			var ref struct {
				Token string `json:"sgid"`
			}
			if json.Unmarshal([]byte(a.Val), &ref) != nil {
				return figure{}, ErrGallery
			}
			item.token = ref.Token
		case "data-trix-attributes":
			if json.Unmarshal([]byte(a.Val), &attrs) != nil {
				return figure{}, ErrGallery
			}
		}
	}
	item.caption = attrs.Caption
	if !item.valid() || attrs.Presentation != "gallery" {
		return figure{}, ErrGallery
	}
	return item, nil
}

// Tokens returns distinct unverified tokens in first-appearance order.
// Verify each one and authorize its target before supplying a preview.
func (doc Gallery) Tokens() []string {
	var tokens []string
	for _, item := range doc.items {
		if !slices.Contains(tokens, item.token) {
			tokens = append(tokens, item.token)
		}
	}
	return tokens
}

// ReplaceTokens returns a copy with temporary upload grants replaced by
// the permanent tokens issued in the caller's attachment transaction.
// Repeated occurrences change together. Other tokens are unchanged.
func (doc Gallery) ReplaceTokens(replacements map[string]string) (Gallery, error) {
	if len(replacements) == 0 {
		return doc, nil
	}
	doc.items = slices.Clone(doc.items)
	for i, item := range doc.items {
		if token, ok := replacements[item.token]; ok {
			doc.items[i].token = token
			if !doc.items[i].valid() {
				return Gallery{}, ErrGallery
			}
		}
	}
	return doc, nil
}

// VerifiedGallery binds each figure to a verified photo ID. The caller
// decides which photos a given reader can see.
type VerifiedGallery struct {
	ids []string // one entry per figure, including repeated photos
	doc Gallery
}

func (VerifiedGallery) String() string     { return "richtext.VerifiedGallery[redacted]" }
func (g VerifiedGallery) GoString() string { return g.String() }

// Verify checks each distinct token once, in document order. Any rejected
// token or empty ID invalidates the entire gallery. Claim uploads first.
func (doc Gallery) Verify(verify func(string) (string, error)) (VerifiedGallery, error) {
	if verify == nil {
		return VerifiedGallery{}, ErrGallery
	}
	ids := make([]string, len(doc.items))
	checked := make(map[string]string)
	for i, f := range doc.items {
		id, ok := checked[f.token]
		if !ok {
			var err error
			id, err = verify(f.token)
			if err != nil || id == "" {
				return VerifiedGallery{}, ErrGallery
			}
			checked[f.token] = id
		}
		ids[i] = id
	}
	return VerifiedGallery{doc: doc, ids: ids}, nil
}

// References returns distinct photo IDs in first-appearance order for a bulk lookup.
func (g VerifiedGallery) References() []string {
	ids := make([]string, 0, len(g.ids))
	for _, id := range g.ids {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// Stored rebuilds private editor markup with the original tokens and captions.
// Recheck access to every referenced photo inside the save transaction.
func (g VerifiedGallery) Stored() (string, error) {
	return g.compose(func(f figure, _ string) (string, error) { return f.markup(Preview{}) })
}

// Editor emits Trix markup using authorized previews keyed by verified photo ID.
func (g VerifiedGallery) Editor(previews map[string]Preview) (string, error) {
	return g.present(previews, func(f figure, p Preview) (string, error) { return f.markup(p) })
}

var galleryFigure = template.Must(template.New("figure").Parse(`<figure><img src="{{.URL}}" alt="{{.Filename}}"><figcaption>{{.Caption}}</figcaption></figure>`))

// Display builds reader HTML and searchable text from previews keyed by
// verified photo ID. Missing previews omit the figure and its caption.
func (g VerifiedGallery) Display(previews map[string]Preview) (Content, error) {
	markup, err := g.present(previews, displayFigure)
	if err != nil {
		return Content{}, err
	}
	content, err := g.doc.links.Parse(markup)
	if err != nil {
		return Content{}, err
	}
	// Parse derives the text but drops images. The block parser sanitized
	// each prose run and html/template escaped each authorized figure.
	//nolint:gosec // Only the composed display markup crosses this boundary.
	content.HTML = template.HTML(markup)
	return content, nil
}

func displayFigure(f figure, p Preview) (string, error) {
	caption := f.caption
	if strings.TrimSpace(caption) == "" {
		caption = p.Filename
	}
	var body strings.Builder
	if err := galleryFigure.Execute(&body, struct {
		Preview
		Caption string
	}{p, caption}); err != nil {
		return "", err
	}
	return body.String(), nil
}

func (g VerifiedGallery) present(previews map[string]Preview, render func(figure, Preview) (string, error)) (string, error) {
	images := g.doc.links
	images.Mailto = false
	return g.compose(func(f figure, id string) (string, error) {
		p, ok := previews[id]
		if !ok {
			return "", nil
		}
		if !images.accept(p.URL) {
			return "", ErrGallery
		}
		return render(f, p)
	})
}

func (g VerifiedGallery) compose(render func(figure, string) (string, error)) (string, error) {
	figures := make([]string, len(g.doc.items))
	for i, item := range g.doc.items {
		markup, err := render(item, g.ids[i])
		if err != nil {
			return "", err
		}
		figures[i] = markup
	}
	var body bytes.Buffer
	for _, b := range g.doc.blocks {
		b.write(&body, figures)
	}
	return body.String(), nil
}

func (b galleryBlock) write(out *bytes.Buffer, figures []string) {
	if b.tag == "" {
		_, _ = out.WriteString(b.prose)
		return
	}
	start := out.Len()
	_, _ = out.WriteString("<" + b.tag + ">")
	content := out.Len()
	for _, child := range b.children {
		child.write(out, figures)
	}
	for _, figure := range figures[b.first:b.end] {
		_, _ = out.WriteString(figure)
	}
	if out.Len() == content {
		out.Truncate(start)
		return
	}
	_, _ = out.WriteString("</" + b.tag + ">")
}
