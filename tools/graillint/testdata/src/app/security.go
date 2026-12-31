package app

import (
	"context"
	"database/sql"
	"fmt"
	"html"
	"html/template"
	"io"
	"math"
	"net/http"
	"time"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/web"
)

type AuthBase struct{ web.Controller }
type CachedController struct{ AuthBase }
type SkippedAllController struct{ AuthBase }
type SkippedOneController struct{ AuthBase }

type DesignerController struct{ web.Controller }
type DevicesController struct{ DesignerController }
type BorrowedController struct{ web.Controller }
type LoanController struct{ BorrowedController }

func requireAuth(c *AuthBase) { toLogin(c) }
func toLogin(c *AuthBase)     { c.RedirectToLogin() }

type AppendingController struct{ web.Controller }
type AppendedController struct{ AppendingController }

func (*AppendingController) Filters() web.Filters[*AppendingController] {
	filters := web.Filters[*AppendingController]{}
	return append(filters, web.Filter[*AppendingController]{Before: func(c *AppendingController) { c.RedirectToLogin() }})
}

type SliceController struct{ web.Controller }
type SlicePageController struct{ SliceController }

func (*SliceController) Filters() web.Filters[*SliceController] {
	return []web.Filter[*SliceController]{{Before: func(c *SliceController) { c.RedirectToLogin() }}}
}

// A sign-in filter for another action says nothing about a filter that can't be read.
type MixedController struct{ web.Controller }
type MixedPageController struct{ MixedController }

func (*MixedController) Filters() web.Filters[*MixedController] {
	return web.Filters[*MixedController]{
		{Name: "admin", Before: func(c *MixedController) { c.RedirectToLogin() }, Only: []string{"Edit"}},
		{Around: around},
	}
}

func around(_ *MixedController, next func()) { next() }

func admit(*DesignerController) {}

func securityFilters(elsewhere func(*BorrowedController)) {
	_ = web.Filters[*AuthBase]{{Name: "requireAuth", Before: requireAuth}}
	_ = web.Filters[*DesignerController]{{Before: admit}}
	_ = web.Filters[*BorrowedController]{{Before: elsewhere}}
	_ = web.Filters[*SkippedAllController]{
		{Skip: "requireAuth"},
	}
	_ = web.Filters[*SkippedOneController]{
		{Skip: "requireAuth", Only: []string{"Public"}},
	}
}

func (*DevicesController) Show() { web.PublicCache{}.Serve(nil) }

func (*MixedPageController) Show() {
	web.PublicCache{}.Serve(nil) // want "public-cache-on-auth"
}

func (*SlicePageController) Show() {
	web.PublicCache{}.Serve(nil) // want "public-cache-on-auth"
}

func (*AppendedController) Show() {
	web.PublicCache{}.Serve(nil) // want "public-cache-on-auth"
}

func (*LoanController) Show() {
	web.PublicCache{}.Serve(nil) // want "public-cache-on-auth"
}

func (c *CachedController) Show(w http.ResponseWriter) {
	c.RevalidatePublic()                                   // want "public-cache-on-auth"
	web.PublicCache{MaxAge: 60}.Bytes(nil)                 // want "public-cache-on-auth"
	w.Header().Set("Cache-Control", "public, max-age=60")  // want "public-cache-on-auth"
	w.Header().Add("cache-control", "max-age=60, PUBLIC")  // want "public-cache-on-auth"
	w.Header().Set("Cache-Control", "private, max-age=60") // safe
	w.Header().Set("Content-Type", "text/plain")           // safe
	//grail:ignore public-cache-on-auth intentionally public
	web.PublicCache{MaxAge: 60}.Bytes(nil)
}

func (c *SkippedAllController) Show(w http.ResponseWriter) {
	web.PublicCache{MaxAge: 60}.Bytes(nil)
	w.Header().Set("Cache-Control", "public, max-age=60")
}

func (c *SkippedOneController) Public(w http.ResponseWriter) {
	c.RevalidatePublic()
	web.PublicCache{MaxAge: 60}.Bytes(nil)
}

func (c *SkippedOneController) Private(w http.ResponseWriter) {
	web.PublicCache{MaxAge: 60}.Bytes(nil) // want "public-cache-on-auth"
}

type GuardedBase struct{ web.Controller }

func (*GuardedBase) Filters() web.Filters[*GuardedBase] {
	return web.Filters[*GuardedBase]{
		{Name: "theme", Before: (*GuardedBase).loadTheme},
		{Name: "members", Before: requireMember, Except: []string{"Open"}},
	}
}

func (*GuardedBase) loadTheme()    {}
func requireMember(c *GuardedBase) { c.RedirectToLogin() }

type ThemelessController struct{ GuardedBase }
type PublicController struct{ GuardedBase }
type CatalogController struct{ PublicController }
type PlainController struct{ GuardedBase }
type GuessController struct{ GuardedBase }

var fewer = []string{"Index"}

func guardedFilters() {
	_ = web.Filters[*ThemelessController]{{Skip: "theme"}}
	_ = web.Filters[*PublicController]{{Skip: "members", Except: []string{"Edit"}}}
	_ = web.Filters[*GuessController]{{Skip: "members", Only: fewer}}
}

func (*ThemelessController) Show() {
	web.PublicCache{}.Serve(nil) // want "public-cache-on-auth"
}

func (*CatalogController) Show() { web.PublicCache{}.Serve(nil) }

func (*CatalogController) Edit() {
	web.PublicCache{}.Serve(nil) // want "public-cache-on-auth"
}

func (*PlainController) Open() { web.PublicCache{}.Serve(nil) }

func (*PlainController) Show() {
	web.PublicCache{}.Serve(nil) // want "public-cache-on-auth"
}

func (*ThemelessController) Open() { web.PublicCache{}.Serve(nil) }

func (*PublicController) Show() { web.PublicCache{}.Serve(nil) }

func (*PublicController) Edit() {
	web.PublicCache{}.Serve(nil) // want "public-cache-on-auth"
}

func (*GuessController) Show() {
	web.PublicCache{}.Serve(nil) // want "public-cache-on-auth"
}

func outboundHTTP(url string, r *http.Request) {
	_, _ = http.Get(url)           // want "unbounded-outbound-http"
	_, _ = http.Post(url, "", nil) // want "unbounded-outbound-http"
	_, _ = http.Head(url)          // want "unbounded-outbound-http"
	_, _ = http.PostForm(url, nil) // want "unbounded-outbound-http"
	_ = http.DefaultClient         // want "unbounded-outbound-http"
	_ = &http.Client{}             // want "unbounded-outbound-http"
	_ = &http.Client{Timeout: time.Second}
	_ = &http.Client{Transport: http.DefaultTransport}
	http.DefaultClient.CloseIdleConnections()
	_ = r.Header.Get("X-Test")
	//grail:ignore unbounded-outbound-http bounded by caller context
	_, _ = http.Get(url)
}

func requestBodies(w http.ResponseWriter, r *http.Request, resp *http.Response) {
	_ = web.FormProtection{
		MaxBytes:          -1,            // want "unbounded-request-body"
		MaxMultipartBytes: math.MaxInt64, // want "unbounded-request-body"
	}
	_ = web.FormProtection{MaxBytes: 1 << 20, MaxMultipartBytes: 8 << 20}
	_, _ = io.ReadAll(r.Body) // want "unbounded-request-body"
	_, _ = io.ReadAll(resp.Body)
	//grail:ignore unbounded-request-body wrapped by FormProtection
	_, _ = io.ReadAll(r.Body)
}

func boundedBodyMaxBytes(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	_, _ = io.ReadAll(r.Body)
}

func boundedBodyLimit(r *http.Request) {
	r.Body = io.NopCloser(io.LimitReader(r.Body, 1<<20))
	_, _ = io.ReadAll(r.Body)
}

func unusedBodyLimits(w http.ResponseWriter, r, other *http.Request) {
	_ = io.LimitReader(r.Body, 1<<20)
	limited := http.MaxBytesReader(w, r.Body, 1<<20)
	other.Body = http.MaxBytesReader(w, other.Body, 1<<20)
	_, _ = io.ReadAll(limited)
	_, _ = io.ReadAll(r.Body) // want "unbounded-request-body"
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
}

func boundedBodyToken(r *http.Request) {
	if web.Token(r) != "" {
		func() {
			_, _ = io.ReadAll(r.Body) // want "unbounded-request-body"
		}()
		_, _ = io.ReadAll(r.Body)
	}
}

func rawHTML(dynamic string) {
	_ = template.HTML(dynamic) // want "raw-html-sink"
	_ = template.HTML("<b>static</b>")
	_ = template.HTML(html.EscapeString(dynamic))
	_ = template.HTML(template.HTMLEscapeString(dynamic))
	_ = template.HTML(richtext.Render(dynamic))
	//grail:ignore raw-html-sink audited sanitizer output
	_ = template.HTML(dynamic)
}

func dynamicSQL(ctx context.Context, db *sql.DB, rdb record.DB, table string) {
	_, _ = db.Query("SELECT * FROM " + table)                    // want "dynamic-sql-string"
	_, _ = db.QueryContext(ctx, fmt.Sprintf("SELECT %s", table)) // want "dynamic-sql-string"
	rdb.Query(ctx, "SELECT * FROM "+table)                       // want "dynamic-sql-string"
	rdb.Query(ctx, "SELECT 1")
	_, _ = db.Exec("DELETE FROM " + table)           // want "dynamic-sql-string"
	_, _ = db.ExecContext(ctx, "DELETE FROM "+table) // want "dynamic-sql-string"
	_ = db.QueryRow("SELECT " + table)               // want "dynamic-sql-string"
	_ = db.QueryRowContext(ctx, "SELECT "+table)     // want "dynamic-sql-string"
	_, _ = db.Prepare("SELECT " + table)             // want "dynamic-sql-string"
	_, _ = db.PrepareContext(ctx, "SELECT "+table)   // want "dynamic-sql-string"
	_, _ = db.Query("SELECT " + "1")
	_, _ = db.QueryContext(ctx, "SELECT 1")
	//grail:ignore dynamic-sql-string internal validated table name
	_, _ = db.Query("SELECT * FROM " + table)
}

func redirects(c *CachedController, w http.ResponseWriter, r *http.Request, form web.Form[Row], next, id string) {
	http.Redirect(w, r, next, http.StatusSeeOther)      // want "unsafe-redirect"
	http.Redirect(w, r, "/"+next, http.StatusSeeOther)  // want "unsafe-redirect"
	http.Redirect(w, r, "//"+next, http.StatusSeeOther) // want "unsafe-redirect"
	http.Redirect(w, r, "/products/"+id+"/photo", http.StatusSeeOther)
	http.Redirect(w, r, "/static", http.StatusSeeOther)
	http.Redirect(w, r, c.ReturnTo("/"), http.StatusSeeOther)
	http.Redirect(w, r, c.BackPath("/"), http.StatusSeeOther)
	http.Redirect(w, r, web.Paths("a", id), http.StatusSeeOther)
	http.Redirect(w, r, form.Action+"/locations", http.StatusSeeOther)
	if web.LocalPath(next) {
		http.Redirect(w, r, next, http.StatusSeeOther)
	}
	if id != "" && web.LocalPath(next) {
		http.Redirect(w, r, next, http.StatusSeeOther)
	}
	//grail:ignore unsafe-redirect validated by upstream allowlist
	http.Redirect(w, r, next, http.StatusSeeOther)
}
