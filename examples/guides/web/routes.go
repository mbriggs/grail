// Package web serves the Grail guides, examples and package directory.
package web

import (
	"embed"
	"encoding/json/v2"
	"encoding/xml"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"time"

	"github.com/mbriggs/grail/web"
)

//go:embed all:views assets content
var source embed.FS

const origin = "https://go-grail.dev"
const entry web.View[*layout, document] = "page.html.grail"

type layout struct {
	web.ViewContent
	document
	Assets               *web.Assets
	Prev, Next, Continue link
	Sections             []section
	Posts                []document
}

// Helpers supplies the bare calls in the site's templates. No request backs a
// page here, so a form would need a controller.
func (l *layout) Helpers() web.PageHelper {
	return (&web.Controller{Assets: l.Assets}).Helpers()
}

func Routes() (http.Handler, error) {
	pages, err := pageHandler()
	if err != nil {
		return nil, err
	}
	public := http.NewServeMux()
	public.Handle("/", pages)
	return (web.App{Env: os.Getenv, Health: true, Public: public}).Handler(nil)
}

func pageHandler() (http.Handler, error) {
	if os.Getenv("GRAIL_RELOAD_VIEWS") != "1" {
		return build(source, published)
	}
	// Rebuild the small site from disk only during local editing.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages, err := build(os.DirFS("web"), preview)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		pages.ServeHTTP(w, r)
	}), nil
}

func build(files fs.FS, serve func(string, []byte) http.HandlerFunc) (http.Handler, error) {
	site, err := render(files)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("GET /assets/{name}", site.assets)
	mux.Handle("GET /search.json", serve("application/json", site.search))
	mux.Handle("GET /sitemap.xml", serve("application/xml", site.sitemap))
	for pattern, body := range site.pages {
		if pattern == "/" {
			pattern = "/{$}"
		}
		mux.Handle("GET "+pattern, serve("text/html; charset=utf-8", body))
	}
	return mux, nil
}

type renderedSite struct {
	assets          *web.Assets
	pages           map[string][]byte
	search, sitemap []byte
}

func render(files fs.FS) (*renderedSite, error) {
	docs, groups, err := catalog(files)
	if err != nil {
		return nil, err
	}
	assets, err := web.LoadAssets(files, "assets")
	if err != nil {
		return nil, err
	}
	views, err := fs.Sub(files, "views")
	if err != nil {
		return nil, err
	}
	set, err := web.LoadViews(views, entry.WithLayout("site"))
	if err != nil {
		return nil, err
	}
	posts, err := articles(files)
	if err != nil {
		return nil, err
	}
	index, err := json.Marshal(searchIndex(docs))
	if err != nil {
		return nil, err
	}
	rendered := make(map[string][]byte)
	pages := append([]document{
		{link: link{"Grail", "/"}, Summary: "A Go web framework for building database-backed applications with PostgreSQL or SQLite."},
		{link: link{"Guides", "/guides"}, Summary: "Build your first application, then follow a request from the browser to the database."},
		{link: link{"API reference", "/api"}, Summary: "Open a package on pkg.go.dev or follow a guide to see it in use."},
		{link: link{"Examples", "/examples"}, Summary: "Follow a feature through a working application, from its routes to its tests."},
		{link: link{"Blog", "/blog"}, Summary: "Notes from building applications with Grail."},
	}, posts...)
	pages = append(pages, docs...)
	var sitemap struct {
		XMLName xml.Name `xml:"http://www.sitemaps.org/schemas/sitemap/0.9 urlset"`
		URLs    []string `xml:"url>loc"`
	}
	for i, page := range pages {
		l := layout{document: page, Sections: groups, Posts: posts, Assets: assets}
		if page.Section != "" {
			l.Continue = l.nextStep()
			if i > len(pages)-len(docs) {
				l.Prev = pages[i-1].link
			}
			if i+1 < len(pages) {
				l.Next = pages[i+1].link
			}
		}
		html, renderErr := entry.Render(set.Snapshot(), &l, page)
		if renderErr != nil {
			return nil, fmt.Errorf("%s: %w", page.URL, renderErr)
		}
		rendered[page.URL] = []byte(html)
		sitemap.URLs = append(sitemap.URLs, origin+page.URL)
	}
	body, err := xml.Marshal(sitemap)
	if err != nil {
		return nil, err
	}
	return &renderedSite{assets: assets, pages: rendered, search: index, sitemap: body}, nil
}

func preview(media string, body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		web.ServePrivate(w, r, media, body)
	}
}

func published(media string, body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cache := web.PublicCache{MaxAge: time.Minute}
		if err := web.Send(r.Context(), w, cache.Bytes(r, media, body)); err != nil {
			web.Failure(w, r, err)
		}
	}
}

func (l *layout) Shop() []link {
	return []link{
		{"Track stock", "/guides/shop"},
		{"Validate edits", "/guides/product-forms"},
		{"Require sign-in", "/guides/authentication"},
		{"Send reset mail", "/guides/password-reset"},
		{"Upload a portrait", "/guides/portrait"},
		{"Queue a restock", "/guides/restocks"},
		{"Run both services", "/guides/deployment"},
	}
}

func (l *layout) nextStep() link {
	steps := l.Shop()
	for i := 1; i < len(steps); i++ {
		if l.Current(steps[i-1].URL) {
			return steps[i]
		}
	}
	return link{}
}

func (l *layout) Current(path string) bool { return path == l.URL }
func (l *layout) Heading() string          { return l.document.Title }
