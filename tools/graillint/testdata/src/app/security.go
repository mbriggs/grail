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

func securityFilters() {
	_ = web.Filters[*SkippedAllController]{
		{Skip: "requireAuth"},
	}
	_ = web.Filters[*SkippedOneController]{
		{Skip: "requireAuth", Only: []string{"Public"}},
	}
}

func (c *CachedController) Show(w http.ResponseWriter) {
	c.RevalidatePublic()                                   // want "public-cache-on-auth"
	web.PublicCache(w)                                     // want "public-cache-on-auth"
	w.Header().Set("Cache-Control", "public, max-age=60")  // want "public-cache-on-auth"
	w.Header().Add("cache-control", "max-age=60, PUBLIC")  // want "public-cache-on-auth"
	w.Header().Set("Cache-Control", "private, max-age=60") // safe
	w.Header().Set("Content-Type", "text/plain")           // safe
	//grail:ignore public-cache-on-auth intentionally public
	web.PublicCache(w)
}

func (c *SkippedAllController) Show(w http.ResponseWriter) {
	web.PublicCache(w)
	w.Header().Set("Cache-Control", "public, max-age=60")
}

func (c *SkippedOneController) Public(w http.ResponseWriter) {
	c.RevalidatePublic()
	web.PublicCache(w)
}

func (c *SkippedOneController) Private(w http.ResponseWriter) {
	web.PublicCache(w) // want "public-cache-on-auth"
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
	_ = io.LimitReader(r.Body, 1<<20)
	_, _ = io.ReadAll(r.Body)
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
