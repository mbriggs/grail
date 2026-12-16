package sqlite

import (
	"context"
	"encoding/json/v2"
	"errors"
	"html/template"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/signed"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Gallery quotes product photos by attachment version. Use a dedicated
// signing purpose and a request-local source product visibility check.
// Authorize the destination product separately before reading or saving.
type Gallery struct {
	Photos
	References *signed.Verifier[string]
	Visible    func(productID int64) bool
}

type galleryItem struct {
	galleryRef
	galleryAttrs
}

type galleryRef struct {
	URL      string `json:"url,omitempty"`
	Filename string `json:"filename,omitempty"`
	Media    string `json:"contentType,omitempty"`
	Token    string `json:"sgid"`
}

type galleryAttrs struct {
	Caption      string `json:"caption"`
	Presentation string `json:"presentation"`
}

var errGallery = errors.New("invalid product gallery")

// Figure prepares a Trix figure for insertion in the editor.
func (g Gallery) Figure(photo inventory.ProductPhoto, caption string) (string, error) {
	if g.Visible == nil || !g.Visible(photo.ProductID) || photo.AccessToken == "" {
		return "", record.ErrStale
	}
	token, err := g.References.SignURL(photo.AccessToken, time.Time{})
	if err != nil {
		return "", err
	}
	return galleryItem{galleryRef{Token: token}, galleryAttrs{caption, "gallery"}}.markup()
}

func (item galleryItem) markup() (string, error) {
	if len(item.Caption) > 1024 || strings.ContainsRune(item.Caption, 0) || item.Presentation != "gallery" {
		return "", errGallery
	}
	attrs, err := json.Marshal(item.galleryAttrs)
	if err != nil {
		return "", err
	}
	ref, err := json.Marshal(item.galleryRef)
	if err != nil {
		return "", err
	}
	return `<figure data-trix-attachment="` + html.EscapeString(string(ref)) + `" data-trix-attributes="` + html.EscapeString(string(attrs)) + `"></figure>`, nil
}

// Leave room for Trix to serialize previews and duplicate captions in
// figcaptions. Only canonical markup counts toward the storage limit.
const (
	galleryStorageLimit = 128 << 10
	galleryEditorLimit  = 512 << 10
)

type galleryDocument struct {
	before, after string
	items         []galleryItem
}

// Trix serializes prose in sibling blocks. Sanitize each side separately
// so that no input element can span the trusted preview boundary.
func parseGallery(source string) (galleryDocument, error) {
	var doc galleryDocument
	if len(source) > galleryEditorLimit || !utf8.ValidString(source) || strings.ContainsRune(source, 0) {
		return doc, errGallery
	}
	nodes, err := html.ParseFragment(strings.NewReader(strings.TrimSpace(source)), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	if err != nil {
		return doc, err
	}
	var prose strings.Builder
	for _, n := range nodes {
		if !hasFigure(n) {
			if err := html.Render(&prose, n); err != nil {
				return doc, err
			}
			continue
		}
		if doc.items != nil || n.DataAtom != atom.Div || n.Namespace != "" {
			return doc, errGallery
		}
		before, err := richtext.Parse(prose.String())
		if err != nil {
			return doc, err
		}
		doc.before = string(before.HTML)
		prose.Reset()
		doc.items, err = galleryItems(n)
		if err != nil {
			return doc, err
		}
	}
	after, err := richtext.Parse(prose.String())
	doc.after = string(after.HTML)
	return doc, err
}

func hasFigure(n *html.Node) bool {
	for node := range n.Descendants() {
		if node.DataAtom == atom.Figure {
			return true
		}
	}
	return n.DataAtom == atom.Figure
}

func galleryItems(group *html.Node) ([]galleryItem, error) {
	var items []galleryItem
	for n := group.FirstChild; n != nil; n = n.NextSibling {
		if n.Type == html.TextNode && strings.Trim(n.Data, " \n") == "" {
			continue
		}
		if n.DataAtom != atom.Figure || n.Namespace != "" || len(items) >= 32 {
			return nil, errGallery
		}
		item, err := parseFigure(n)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

func parseFigure(n *html.Node) (galleryItem, error) {
	var item galleryItem
	for _, a := range n.Attr {
		switch a.Key {
		case "data-trix-attachment":
			var ref struct {
				Token string `json:"sgid"`
			}
			if json.Unmarshal([]byte(a.Val), &ref) != nil {
				return galleryItem{}, errGallery
			}
			item.Token = ref.Token
		case "data-trix-attributes":
			if json.Unmarshal([]byte(a.Val), &item.galleryAttrs) != nil {
				return galleryItem{}, errGallery
			}
		}
	}
	if item.Token == "" || item.Presentation != "gallery" {
		return galleryItem{}, errGallery
	}
	return item, nil
}

// Resolve the whole gallery in one snapshot, retaining duplicate positions.
func (g Gallery) resolve(ctx context.Context, db sqlite.DB, items []galleryItem) ([]inventory.ProductPhoto, error) {
	if len(items) == 0 {
		return nil, nil
	}
	keys := make([]string, len(items))
	for i, item := range items {
		token, err := g.References.Verify(item.Token)
		if err != nil {
			return nil, errGallery
		}
		keys[i] = token
	}
	f := inventory.ProductPhotos
	rows, err := f.Where(f.AccessToken.In(keys...)).All(ctx, db)
	if err != nil {
		return nil, err
	}
	byKey := make(map[string]inventory.ProductPhoto, len(rows))
	for _, row := range rows {
		if g.Visible != nil && g.Visible(row.ProductID) {
			byKey[row.AccessToken] = row
		}
	}
	ordered := make([]inventory.ProductPhoto, len(keys))
	for i, key := range keys {
		ordered[i] = byKey[key]
	}
	return ordered, nil
}

func (doc galleryDocument) markup() (string, error) {
	if len(doc.items) == 0 {
		return doc.before + doc.after, nil
	}
	var body strings.Builder
	body.WriteString(doc.before)
	body.WriteString("<div>")
	for _, item := range doc.items {
		markup, err := item.markup()
		if err != nil {
			return "", err
		}
		body.WriteString(markup)
	}
	body.WriteString("</div>")
	body.WriteString(doc.after)
	return body.String(), nil
}

// Edit rebuilds the editor value with only currently visible figures.
func (g Gallery) Edit(ctx context.Context, source string) (string, error) {
	doc, err := parseGallery(source)
	if err != nil {
		return "", err
	}
	rows, err := g.resolve(ctx, g.DB, doc.items)
	if err != nil {
		return "", err
	}
	visible := doc.items[:0]
	expires := time.Now().Add(5 * time.Minute)
	for i, row := range rows {
		if row.AccessToken != "" {
			link, err := g.Links.SignURL(row.AccessToken, expires)
			if err != nil {
				return "", err
			}
			item := doc.items[i]
			item.URL, item.Media, item.Filename = "/photos/"+link, "image/png", row.Filename
			visible = append(visible, item)
		}
	}
	doc.items = visible
	return doc.markup()
}

// Save rejects a stale source even if the destination revision still matches.
func (g Gallery) Save(ctx context.Context, id, version int64, source string) error {
	doc, err := parseGallery(source)
	if err != nil {
		return err
	}
	markup, err := doc.markup()
	if err != nil {
		return err
	}
	if len(markup) > galleryStorageLimit {
		return errGallery
	}
	_, err = sqlite.Transaction(ctx, g.DB, func(tx *sqlite.Tx) (inventory.Product, error) {
		rows, err := g.resolve(ctx, tx, doc.items)
		if err != nil {
			return inventory.Product{}, err
		}
		for _, row := range rows {
			if row.AccessToken == "" {
				return inventory.Product{}, record.ErrStale
			}
		}
		p := inventory.Products
		return p.Update(ctx, tx, id, version, p.Gallery.Set(markup))
	})
	return err
}

var galleryFigure = template.Must(template.New("figure").Parse(`<figure><img src="/photos/{{.Link}}" alt="{{.Filename}}"><figcaption>{{.Caption}}</figcaption></figure>`))

// Render omits revoked figures and their captions. Never serve stored
// editor markup directly. Only short-lived thumbnail links reach readers.
func (g Gallery) Render(ctx context.Context, source string) (richtext.Content, error) {
	doc, err := parseGallery(source)
	if err != nil {
		return richtext.Content{}, err
	}
	rows, err := g.resolve(ctx, g.DB, doc.items)
	if err != nil {
		return richtext.Content{}, err
	}
	var body strings.Builder
	expires := time.Now().Add(5 * time.Minute)
	for i, row := range rows {
		if row.AccessToken == "" {
			continue
		}
		link, err := g.Links.SignURL(row.AccessToken, expires)
		if err != nil {
			return richtext.Content{}, err
		}
		caption := doc.items[i].Caption
		if strings.TrimSpace(caption) == "" {
			caption = row.Filename
		}
		if err := galleryFigure.Execute(&body, struct{ Link, Filename, Caption string }{link, row.Filename, caption}); err != nil {
			return richtext.Content{}, err
		}
	}
	if body.Len() == 0 {
		return richtext.Parse(doc.before + doc.after)
	}
	markup := doc.before + "<div>" + body.String() + "</div>" + doc.after
	content, err := richtext.Parse(markup)
	if err != nil {
		return richtext.Content{}, err
	}
	content.HTML = template.HTML(markup)
	return content, nil
}
