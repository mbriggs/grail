package sqlite

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"html/template"
	"iter"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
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
	Bucket     *GalleryBucket
	Visible    func(productID int64) bool
	pending    *signed.Verifier[photoEdit]
	editor     string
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
		return "", sqlite.ErrStale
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
	blocks []galleryBlock
	items  []galleryItem
}

// Keep one flat list for authorization and the original ranges for display.
// Each block holds sanitized prose, nested blocks or a range of figures.
type galleryBlock struct {
	prose      string
	tag        string
	children   []galleryBlock
	first, end int
}

var galleryLinks = richtext.LinkPolicy{LocalPaths: true}

func parseGallery(source string) (galleryDocument, error) {
	var doc galleryDocument
	if len(source) > galleryEditorLimit || !utf8.ValidString(source) || strings.ContainsRune(source, 0) {
		return doc, errGallery
	}
	nodes, err := html.ParseFragment(strings.NewReader(strings.TrimSpace(source)), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	if err != nil {
		return doc, err
	}
	doc.blocks, err = doc.parseBlocks(slices.Values(nodes), 0)
	return doc, err
}

// Sanitize runs independently so no prose tag spans a trusted preview.
func (doc *galleryDocument) parseBlocks(nodes iter.Seq[*html.Node], depth int) ([]galleryBlock, error) {
	if depth > 100 {
		return nil, errGallery
	}
	var blocks []galleryBlock
	var prose strings.Builder
	flush := func() error {
		if prose.Len() == 0 {
			return nil
		}
		content, err := galleryLinks.Parse(prose.String())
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

func (doc *galleryDocument) parseBlock(n *html.Node, depth int) (galleryBlock, error) {
	if n.Namespace != "" || (n.DataAtom != atom.Div && n.DataAtom != atom.Blockquote) {
		return galleryBlock{}, errGallery
	}
	block := galleryBlock{tag: n.Data}
	if n.DataAtom == atom.Div {
		for child := range n.ChildNodes() {
			if child.DataAtom != atom.Figure {
				continue
			}
			items, err := galleryItems(n)
			if err != nil || len(doc.items)+len(items) > 32 {
				return galleryBlock{}, errGallery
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
	byKey := make(map[string]inventory.ProductPhoto, len(keys))
	const query = `WITH wanted AS (SELECT value FROM json_each(?1))
 SELECT access_token,product_id,filename FROM product_photos WHERE access_token IN wanted
 UNION ALL SELECT access_token,product_id,filename FROM gallery_photos WHERE access_token IN wanted`
	var photo inventory.ProductPhoto
	dest := []any{&photo.AccessToken, &photo.ProductID, &photo.Filename}
	err := sqlite.ForEach(ctx, db, query, []any{sqlite.JSON(keys)}, dest, func() error {
		byKey[photo.AccessToken] = photo
		return nil
	})
	if err != nil {
		return nil, err
	}
	ordered := make([]inventory.ProductPhoto, len(keys))
	for i, key := range keys {
		if row, ok := byKey[key]; ok && g.Visible != nil && g.Visible(row.ProductID) {
			ordered[i] = row
		}
	}
	return ordered, nil
}

func (doc galleryDocument) markup() (string, error) {
	figures := make([]string, len(doc.items))
	for i, item := range doc.items {
		html, err := item.markup()
		if err != nil {
			return "", err
		}
		figures[i] = html
	}
	return doc.compose(figures), nil
}

func (doc galleryDocument) compose(figures []string) string {
	var body bytes.Buffer
	for _, b := range doc.blocks {
		b.write(&body, figures)
	}
	return body.String()
}

func (b galleryBlock) write(out *bytes.Buffer, figures []string) {
	if b.tag == "" {
		out.WriteString(b.prose)
		return
	}
	start := out.Len()
	out.WriteString("<" + b.tag + ">")
	content := out.Len()
	for _, child := range b.children {
		child.write(out, figures)
	}
	for _, figure := range figures[b.first:b.end] {
		out.WriteString(figure)
	}
	if out.Len() == content {
		out.Truncate(start)
		return
	}
	out.WriteString("</" + b.tag + ">")
}

// Edit rebuilds the editor value with only currently visible figures.
func (g Gallery) Edit(ctx context.Context, source string) (string, error) {
	return g.present(ctx, source, true)
}

// Save rejects a stale source even if the destination revision still matches.
func (g Gallery) Save(ctx context.Context, id, version int64, source string) error {
	doc, err := parseGallery(source)
	if err != nil {
		return err
	}
	_, err = sqlite.Transaction(ctx, g.DB, func(tx *sqlite.Tx) (inventory.Product, error) {
		if claimErr := g.claim(ctx, tx, id, version, doc.items); claimErr != nil {
			return inventory.Product{}, claimErr
		}
		markup, markupErr := doc.markup()
		if markupErr != nil {
			return inventory.Product{}, markupErr
		}
		if len(markup) > galleryStorageLimit {
			return inventory.Product{}, errGallery
		}
		rows, markupErr := g.resolve(ctx, tx, doc.items)
		if markupErr != nil {
			return inventory.Product{}, markupErr
		}
		keep := make([]string, 0, len(rows))
		for _, row := range rows {
			if row.AccessToken == "" {
				return inventory.Product{}, sqlite.ErrStale
			}
			keep = append(keep, row.AccessToken)
		}
		f := inventory.GalleryPhotos
		if _, deleteAllErr := f.Where(f.ProductID.Eq(id), f.AccessToken.NotIn(keep...)).DeleteAll(ctx, tx); deleteAllErr != nil {
			return inventory.Product{}, deleteAllErr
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
	markup, err := g.present(ctx, source, false)
	if err != nil {
		return richtext.Content{}, err
	}
	content, err := galleryLinks.Parse(markup)
	if err != nil {
		return richtext.Content{}, err
	}
	// Parse supplies plain text but drops images. parseBlocks already sanitizes
	// each prose run, and present builds authorized figures with html/template.
	//nolint:gosec // Only the composed display markup crosses this boundary.
	content.HTML = galleryLinks.AutoLink(template.HTML(markup))
	return content, nil
}

func (g Gallery) present(ctx context.Context, source string, editing bool) (string, error) {
	doc, err := parseGallery(source)
	if err != nil {
		return "", err
	}
	rows, err := g.resolve(ctx, g.DB, doc.items)
	if err != nil {
		return "", err
	}
	figures := make([]string, len(rows))
	expires := time.Now().Add(5 * time.Minute)
	for i, row := range rows {
		if row.AccessToken == "" {
			continue
		}
		link, err := g.Links.SignURL(row.AccessToken, expires)
		if err != nil {
			return "", err
		}
		item := doc.items[i]
		if editing {
			item.URL, item.Media, item.Filename = "/photos/"+link, "image/png", row.Filename
			figures[i], err = item.markup()
			if err != nil {
				return "", err
			}
			continue
		}
		caption := item.Caption
		if strings.TrimSpace(caption) == "" {
			caption = row.Filename
		}
		var body strings.Builder
		if err := galleryFigure.Execute(&body, struct{ Link, Filename, Caption string }{link, row.Filename, caption}); err != nil {
			return "", err
		}
		figures[i] = body.String()
	}
	return doc.compose(figures), nil
}
