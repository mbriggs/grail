package web

import (
	"bytes"
	"fmt"
	"html/template"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

type link struct{ Title, URL string }
type result struct {
	Title, URL, Text string
}

type document struct {
	link
	Section, Summary string
	HTML             template.HTML
	Headings         []result
}

// The order here also determines the previous and next chapters.
var chapters = []struct {
	id, title string
	topics    []string
}{
	{"start", "Start here", []string{"getting-started", "shop", "application-layout"}},
	{"data", "Work with data", []string{"migrations", "queries", "reviews", "review-report", "stock-view", "transactions", "compact-records"}},
	{"web", "Build pages", []string{"routing", "templates", "assets", "cards", "forms", "partial-updates", "notes", "photo-gallery", "product-video"}},
	{"accounts", "Manage accounts", []string{"authentication", "password-reset", "nested-routes", "portrait", "portrait-mirror", "portrait-cleanup", "packing-links"}},
	{"services", "Connect services", []string{"restocks", "batches", "live-stock", "stock-channel", "push", "calendar", "warehouses", "cache", "cache-operations", "inbound", "supplier"}},
	{"operations", "Run the shop", []string{"testing", "reporting", "recovery", "backup", "postgres-restore", "deployment", "upgrades"}},
}

type section struct {
	ID, Title string
	Chapters  []document
}

func articles(files fs.FS) ([]document, error) {
	var posts []document
	for _, slug := range []string{"second-product"} {
		post, err := readDocument(files, "blog/"+slug)
		if err != nil {
			return nil, err
		}
		post.URL = "/blog/" + slug
		posts = append(posts, post)
	}
	return posts, nil
}

func readDocument(files fs.FS, name string) (document, error) {
	raw, err := fs.ReadFile(files, "content/"+name+".md")
	if err != nil {
		return document{}, err
	}
	doc, err := readGuide(raw)
	if err != nil {
		return document{}, fmt.Errorf("%s: %w", name, err)
	}
	return doc, nil
}

func catalog(files fs.FS) ([]document, []section, error) {
	var docs []document
	var groups []section
	for _, group := range chapters {
		start := len(docs)
		for _, name := range group.topics {
			doc, err := readDocument(files, name)
			if err != nil {
				return nil, nil, err
			}
			doc.Section = group.title
			doc.URL = "/guides/" + name
			docs = append(docs, doc)
		}
		groups = append(groups, section{group.id, group.title, docs[start:]})
	}
	return docs, groups, nil
}

// Each chapter starts with its title and one paragraph for the index.
// Explicit IDs keep bookmarks working through title edits.
func readGuide(raw []byte) (document, error) {
	var doc document
	parts := bytes.SplitN(raw, []byte("\n\n"), 3)
	if len(parts) != 3 || !bytes.HasPrefix(parts[0], []byte("# ")) {
		return doc, fmt.Errorf("expected a title, summary and body")
	}
	doc.Title = string(parts[0][2:])
	doc.Summary = strings.Join(strings.Fields(string(parts[1])), " ")
	src := parts[2]
	md := goldmark.New(goldmark.WithExtensions(extension.Table), goldmark.WithParserOptions(parser.WithAttribute()))
	if !plainSummary(md, doc.Summary) {
		return doc, fmt.Errorf("expected a plain text summary, move links and formatting into the body")
	}
	root := md.Parser().Parse(text.NewReader(src))
	seen := map[string]bool{}
	start := 0
	for n := root.FirstChild(); n != nil; n = n.NextSibling() {
		h, ok := n.(*ast.Heading)
		if !ok {
			continue
		}
		heading, err := linkHeading(h, src)
		if err != nil {
			return doc, err
		}
		if seen[heading.URL] {
			return doc, fmt.Errorf("duplicate heading ID %q", heading.URL)
		}
		seen[heading.URL] = true
		if h.Level == 2 {
			if last := len(doc.Headings) - 1; last >= 0 {
				doc.Headings[last].Text = string(src[start:h.Lines().At(0).Start])
			}
			start = h.Lines().At(0).Stop
			doc.Headings = append(doc.Headings, heading)
		}
	}
	if len(doc.Headings) == 0 {
		return doc, fmt.Errorf("expected a section heading")
	}
	doc.Headings[len(doc.Headings)-1].Text = string(src[start:])
	var buf bytes.Buffer
	if err := md.Renderer().Render(&buf, src, root); err != nil {
		return doc, err
	}
	// #nosec G203 -- Goldmark renders repository Markdown with raw HTML disabled.
	doc.HTML = template.HTML(buf.String())
	return doc, nil
}

// Link the heading itself so its accessible name contains the title once.
// Keep inline formatting in the article and plain text in navigation and search.
func linkHeading(h *ast.Heading, src []byte) (result, error) {
	id, _ := h.AttributeString("id")
	name, _ := id.([]byte)
	if len(name) == 0 {
		return result{}, fmt.Errorf("missing heading ID")
	}
	var title strings.Builder
	err := ast.Walk(h, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch part := n.(type) {
		case *ast.Link, *ast.AutoLink:
			return ast.WalkStop, fmt.Errorf("heading %q is already a permalink, move links into the body", name)
		case *ast.Text:
			title.Write(part.Value(src))
		}
		return ast.WalkContinue, nil
	})
	if err != nil {
		return result{}, err
	}
	label := strings.TrimSpace(title.String())
	if label == "" || h.Lines().Len() == 0 {
		return result{}, fmt.Errorf("missing title for heading %q", name)
	}
	anchor := ast.NewLink()
	anchor.Destination = append([]byte("#"), name...)
	for h.HasChildren() {
		anchor.AppendChild(anchor, h.FirstChild())
	}
	h.AppendChild(h, anchor)
	return result{Title: label, URL: string(anchor.Destination)}, nil
}

// The directory, search index and meta description all reuse this paragraph.
func plainSummary(md goldmark.Markdown, summary string) bool {
	p := md.Parser().Parse(text.NewReader([]byte(summary))).FirstChild()
	if p == nil || p.Kind() != ast.KindParagraph || p.NextSibling() != nil {
		return false
	}
	for n := p.FirstChild(); n != nil; n = n.NextSibling() {
		if n.Kind() != ast.KindText {
			return false
		}
	}
	return true
}

func searchIndex(docs []document) []result {
	var rows []result
	for _, d := range docs {
		rows = append(rows, result{d.Title, d.URL, d.Summary})
		for _, h := range d.Headings {
			rows = append(rows, result{d.Title + " / " + h.Title, d.URL + h.URL, h.Text})
		}
	}
	return rows
}

// Match each public package to a worked example. Keep the chapter's title
// in one place so editorial changes also reach the API directory.
var packageGuides = map[string]string{
	"actioncable":       "stock-channel",
	"arel":              "review-report",
	"cable":             "live-stock",
	"cache":             "cache",
	"cache/memory":      "cache",
	"calendar":          "calendar",
	"job":               "restocks",
	"job/sqlite":        "recovery",
	"mailbox":           "inbound",
	"mailer":            "inbound",
	"mailer/deliveries": "inbound",
	"mailer/preview":    "password-reset",
	"migrate":           "migrations",
	"model":             "forms",
	"params":            "partial-updates",
	"publichttp":        "supplier",
	"record":            "reviews",
	"record/core":       "transactions",
	"record/sqlite":     "transactions",
	"recordgen":         "stock-view",
	"report":            "reporting",
	"richtext":          "notes",
	"schema":            "stock-view",
	"schema/sqlite":     "stock-view",
	"signed":            "packing-links",
	"storage":           "portrait",
	"storage/media":     "product-video",
	"testdb":            "reviews",
	"web":               "nested-routes",
	"web/webtest":       "testing",
	"webpush":           "push",
}

type reference struct {
	Name  string
	Guide link
}

func (l *layout) Packages() ([]reference, error) {
	guides := make(map[string]link)
	for _, group := range l.Sections {
		for _, doc := range group.Chapters {
			guides[doc.URL] = doc.link
		}
	}
	var refs []reference
	for _, name := range slices.Sorted(maps.Keys(packageGuides)) {
		url := "/guides/" + packageGuides[name]
		guide, ok := guides[url]
		if !ok {
			return nil, fmt.Errorf("missing guide %s for %s", url, name)
		}
		refs = append(refs, reference{name, guide})
	}
	return refs, nil
}
