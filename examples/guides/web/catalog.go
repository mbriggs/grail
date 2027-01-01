package web

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"golang.org/x/net/html"
)

type link struct{ Title, URL string }
type result struct {
	Title, URL, Text string
	Packages         []string `json:",omitempty"`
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
	{"tutorial", "Build a blog", []string{"getting-started", "blog-authors", "blog-drafts", "blog-comments", "blog-live", "blog-subscribers", "blog-deploy"}},
	{"data", "Work with data", []string{"database", "relations", "validation", "save-records", "find-records"}},
	{"web", "Build pages", []string{"routes", "controllers", "pages", "forms", "updates", "assets"}},
	{"accounts", "Manage accounts", []string{"sign-in", "accounts"}},
	{"services", "Add jobs, email and APIs", []string{"jobs", "email", "files", "caching", "api", "agents"}},
	{"operations", "Test and run it", []string{"testing", "errors", "commands", "security", "production"}},
	{"shop", "Shop basics", []string{"shop", "product-forms", "authentication", "password-reset", "portrait", "restocks", "deployment"}},
	{"shop-data", "Shop data", []string{"migrations", "reviews", "review-report", "composite-keys", "stock-view", "transactions", "replicas", "stocktake"}},
	{"shop-pages", "Shop pages", []string{"application-layout", "routing", "nested-routes", "cards", "questions", "partial-updates", "notes", "photo-gallery", "product-video"}},
	{"shop-services", "Shop services", []string{"batches", "live-stock", "stock-channel", "push", "calendar", "warehouses", "cache", "cache-operations", "inbound", "supplier", "portrait-mirror", "portrait-cleanup", "packing-links"}},
	{"shop-operations", "Shop operations", []string{"product-testing", "reporting", "recovery", "backup", "postgres-restore", "upgrades"}},
}

type section struct {
	ID, Title string
	Chapters  []document
}

// Shop says that the chapters are examples on a shop, and not the guide to a subject.
func (s section) Shop() bool { return strings.HasPrefix(s.ID, "shop") }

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
			doc.Headings = append(doc.Headings, heading)
		}
	}
	if len(doc.Headings) == 0 {
		return doc, fmt.Errorf("expected a section heading")
	}
	var buf bytes.Buffer
	if err := md.Renderer().Render(&buf, src, root); err != nil {
		return doc, err
	}
	if err := indexText(buf.Bytes(), doc.Headings); err != nil {
		return doc, err
	}
	// #nosec G203 -- Goldmark renders repository Markdown with raw HTML disabled.
	//grail:ignore raw-html-sink Goldmark renders repository Markdown with raw HTML disabled
	doc.HTML = template.HTML(buf.String())
	return doc, nil
}

// Index the words and code a reader sees. Link destinations, Markdown
// delimiters and heading IDs would otherwise match unrelated searches.
func indexText(page []byte, headings []result) error {
	tokens := html.NewTokenizer(bytes.NewReader(page))
	sections := make([][]byte, 0, len(headings))
	for kind := tokens.Next(); kind != html.ErrorToken; kind = tokens.Next() {
		if kind == html.StartTagToken {
			if name, _ := tokens.TagName(); string(name) == "h2" {
				sections = append(sections, nil)
			}
		}
		if kind == html.TextToken && len(sections) > 0 {
			i := len(sections) - 1
			sections[i] = append(sections[i], tokens.Text()...)
		}
	}
	if err := tokens.Err(); !errors.Is(err, io.EOF) {
		return err
	}
	if len(sections) != len(headings) {
		return fmt.Errorf("rendered %d sections for %d headings", len(sections), len(headings))
	}
	for i, h := range headings {
		body := strings.TrimPrefix(string(sections[i]), h.Title)
		headings[i].Text = strings.Join(strings.Fields(body), " ")
	}
	return nil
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
	if label == "" {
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
	packages := make(map[string][]string)
	for _, name := range slices.Sorted(maps.Keys(packageGuides)) {
		url := "/guides/" + packageGuides[name]
		packages[url] = append(packages[url], name)
	}
	var rows []result
	for _, d := range docs {
		rows = append(rows, result{Title: d.Title, URL: d.URL, Text: d.Summary, Packages: packages[d.URL]})
		for _, h := range d.Headings {
			h.Title = d.Title + " / " + h.Title
			h.URL = d.URL + h.URL
			h.Packages = packages[h.URL]
			rows = append(rows, h)
		}
	}
	return rows
}

// Match each public package to a worked example. Keep the chapter's title
// in one place so editorial changes also reach the API directory.
var packageGuides = map[string]string{
	"actioncable":           "stock-channel",
	"actioncable/cabletest": "stock-channel#test",
	"arel":                  "review-report",
	"cable":                 "live-stock",
	"cable/pg":              "live-stock#local",
	"cache":                 "caching",
	"cache/memory":          "cache#local",
	"cache/rails":           "cache#identity",
	"calendar":              "calendar",
	"job":                   "jobs",
	"job/admin":             "recovery",
	"job/jobtest":           "testing#jobs",
	"mailbox":               "inbound",
	"mailer":                "email",
	"mailer/deliveries":     "inbound#duplicate",
	"mailer/preview":        "email#preview",
	"migrate":               "database",
	"migrate/pg":            "migrations#postgresql",
	"model":                 "forms",
	"helper":                "pages",
	"mcp":                   "authentication#agents",
	"mcp/mcptest":           "authentication#agents",
	"oauth":                 "authentication#other-apps",
	"oauth/oauthtest":       "authentication#other-apps",
	"params":                "partial-updates",
	"publichttp":            "supplier",
	"record":                "save-records",
	"record/pg":             "transactions#postgresql",
	"record/sqlite":         "restocks#sale",
	"recordgen":             "stock-view",
	"report":                "reporting",
	"richtext":              "notes",
	"schema":                "stock-view",
	"schema/pg":             "stock-view#postgresql",
	"schema/sqlite":         "stock-view",
	"signed":                "packing-links",
	"storage":               "files",
	"storage/media":         "product-video",
	"testdb":                "product-testing#isolation",
	"testdb/pg":             "product-testing#isolation",
	"turbo":                 "stock-channel#html",
	"web":                   "routes",
	"web/browser":           "routing",
	"web/browsertest":       "testing#browser",
	"web/webtest":           "testing",
	"webpush":               "push",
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
			for _, h := range doc.Headings {
				path := doc.URL + h.URL
				guides[path] = link{h.Title, path}
			}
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
