package web

import (
	"bytes"
	"fmt"
	"html/template"
	"io/fs"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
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
	Headings         []result
	HTML             template.HTML
}

// The order here also determines the previous and next chapters.
var chapters = []struct{ section, name string }{
	{"Start here", "getting-started"},
	{"Start here", "application-layout"},
	{"Data", "migrations"},
	{"Data", "queries"},
	{"Web", "routing"},
	{"Web", "templates"},
	{"Web", "forms"},
	{"Web", "authentication"},
	{"Web", "password-reset"},
	{"Web", "portrait"},
	{"Operations", "restocks"},
	{"Operations", "live-stock"},
	{"Operations", "calendar"},
	{"Operations", "cache"},
	{"Operations", "testing"},
	{"Operations", "reporting"},
	{"Operations", "backup"},
}

func catalog(files fs.FS) ([]document, error) {
	var docs []document
	for _, chapter := range chapters {
		raw, err := fs.ReadFile(files, "content/"+chapter.name+".md")
		if err != nil {
			return nil, err
		}
		doc, err := readGuide(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", chapter.name, err)
		}
		doc.Section = chapter.section
		doc.URL = "/guides/" + chapter.name
		docs = append(docs, doc)
	}
	return docs, nil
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
	md := goldmark.New(goldmark.WithParserOptions(parser.WithAttribute()))
	root := md.Parser().Parse(text.NewReader(src))
	seen := map[string]bool{}
	start := 0
	for n := root.FirstChild(); n != nil; n = n.NextSibling() {
		h, ok := n.(*ast.Heading)
		if !ok {
			continue
		}
		id, _ := h.AttributeString("id")
		name, _ := id.([]byte)
		slug := string(name)
		if slug == "" || seen[slug] || h.Lines().Len() == 0 {
			return doc, fmt.Errorf("missing or duplicate heading ID %q", slug)
		}
		seen[slug] = true
		if h.Level == 2 {
			if last := len(doc.Headings) - 1; last >= 0 {
				doc.Headings[last].Text = string(src[start:h.Lines().At(0).Start])
			}
			start = h.Lines().At(0).Stop
			doc.Headings = append(doc.Headings, result{Title: string(h.Lines().Value(src)), URL: "#" + slug})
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
	// Only repository-authored Markdown reaches this boundary.
	doc.HTML = template.HTML(buf.String())
	return doc, nil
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
