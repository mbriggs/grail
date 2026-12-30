package web_test

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/browsertest"
)

type packedController struct{ web.Controller }

const page = "text/html; charset=utf-8"

var family = []byte("<!doctype html><title>Family</title>" + strings.Repeat("<p>A mug</p>", 500))

func (c *packedController) Page(context.Context) (web.Response, error) {
	return func(w http.ResponseWriter) error {
		web.ServePrivate(w, c.Request, page, family)
		return nil
	}, nil
}

func (c *packedController) Secret(ctx context.Context) (web.Response, error) {
	c.Compress = false
	return c.Page(ctx)
}

func (c *packedController) Short(context.Context) (web.Response, error) {
	return web.RenderText("short", http.StatusOK), nil
}

func (c *packedController) JSON(context.Context) (web.Response, error) {
	return web.RenderJSON(strings.Repeat("mug", 1000), http.StatusOK), nil
}

func (c *packedController) Image(context.Context) (web.Response, error) {
	return func(w http.ResponseWriter) error {
		web.ServePrivate(w, c.Request, "image/png", family)
		return nil
	}, nil
}

func (c *packedController) Stream(context.Context) (web.Response, error) {
	return web.Stream(func(w http.ResponseWriter) { _, _ = w.Write(family) }), nil
}

func (c *packedController) Public(context.Context) (web.Response, error) {
	return web.PublicCache{MaxAge: 60e9}.Bytes(c.Request, page, family), nil
}

func (c *packedController) Encoded(context.Context) (web.Response, error) {
	return func(w http.ResponseWriter) error {
		w.Header().Set("Content-Type", page)
		w.Header().Set("Content-Encoding", "br")
		_, err := w.Write(family)
		return err
	}, nil
}

func (c *packedController) Trailer(context.Context) (web.Response, error) {
	return func(w http.ResponseWriter) error {
		w.Header().Set("Content-Type", page)
		w.Header().Set("Trailer", "X-Sum")
		w.Header().Set("X-Sum", "1")
		_, err := w.Write(family)
		return err
	}, nil
}

func (c *packedController) Random(context.Context) (web.Response, error) {
	data := make([]byte, 4096)
	_, _ = rand.Read(data)
	return web.RenderText(string(data), http.StatusOK), nil
}

// The filters make the action run later, while the response is staged.
type filteredController struct{ packedController }

func (*filteredController) Filters() web.Filters[*filteredController] {
	return web.Filters[*filteredController]{{After: func(*filteredController, context.Context) error { return nil }}}
}

var errOutOfMugs = errors.New("out of mugs")

type rescuingController struct{ packedController }

func (*rescuingController) Filters() web.Filters[*rescuingController] {
	return web.Filters[*rescuingController]{{Rescue: func(c *rescuingController, ctx context.Context, _ error) (web.Response, error) { return c.Page(ctx) }}}
}

func (c *rescuingController) Fail(context.Context) (web.Response, error) {
	c.Compress = false
	return nil, errOutOfMugs
}

func packedPages(compress bool) *http.ServeMux {
	mux := http.NewServeMux()
	base := packedController{web.Controller{Compress: compress}}
	for path, action := range map[string]func(*packedController, context.Context) (web.Response, error){
		"/page": (*packedController).Page, "/secret": (*packedController).Secret, "/short": (*packedController).Short, "/json": (*packedController).JSON,
		"/image": (*packedController).Image, "/stream": (*packedController).Stream, "/public": (*packedController).Public, "/encoded": (*packedController).Encoded,
		"/trailer": (*packedController).Trailer, "/random": (*packedController).Random,
	} {
		mux.HandleFunc(path, web.Action(base, action))
	}
	mux.HandleFunc("/sensitive", web.SensitiveHTML(web.Action(base, (*packedController).Page)))
	filtered := web.BindActions(filteredController{base}, web.Methods[*filteredController]{Show: (*filteredController).Page, Edit: (*filteredController).Secret})
	mux.HandleFunc("/filtered", filtered.Show)
	mux.HandleFunc("/filtered-secret", filtered.Edit)
	mux.HandleFunc("/rescued-secret", web.BindActions(rescuingController{base}, web.Methods[*rescuingController]{Show: (*rescuingController).Fail}).Show)
	return mux
}

func TestCompress(t *testing.T) {
	t.Parallel()
	on, off := packedPages(true), packedPages(false)
	for name, c := range map[string]struct {
		mux             *http.ServeMux
		path, site, own string
		method, header  string
		packed          bool
	}{
		"a page":                {mux: on, path: "/page", site: "same-origin", packed: true},
		"typed address":         {mux: on, path: "/page", site: "none", packed: true},
		"json":                  {mux: on, path: "/json", site: "same-origin", packed: true},
		"not turned on":         {mux: off, path: "/page", site: "same-origin"},
		"turned off by action":  {mux: on, path: "/secret", site: "same-origin"},
		"after filter":          {mux: on, path: "/filtered", site: "same-origin", packed: true},
		"filter and secret":     {mux: on, path: "/filtered-secret", site: "same-origin"},
		"rescue and secret":     {mux: on, path: "/rescued-secret", site: "same-origin"},
		"sensitive":             {mux: on, path: "/sensitive", site: "same-origin"},
		"trailer":               {mux: on, path: "/trailer", site: "same-origin"},
		"random":                {mux: on, path: "/random", site: "same-origin"},
		"another site":          {mux: on, path: "/page", site: "cross-site"},
		"a sibling domain":      {mux: on, path: "/page", site: "same-site"},
		"an old browser":        {mux: on, path: "/page"},
		"two values":            {mux: on, path: "/page", site: "same-origin,cross-site"},
		"client takes no gzip":  {mux: on, path: "/page", site: "same-origin", own: "identity"},
		"short":                 {mux: on, path: "/short", site: "same-origin"},
		"image":                 {mux: on, path: "/image", site: "same-origin"},
		"stream":                {mux: on, path: "/stream", site: "same-origin"},
		"encoded by the action": {mux: on, path: "/encoded", site: "same-origin"},
		"part of a page":        {mux: on, path: "/page", site: "same-origin", header: "Range: bytes=0-1999"},
		"head":                  {mux: on, path: "/page", site: "same-origin", method: http.MethodHead},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			method := c.method
			if method == "" {
				method = http.MethodGet
			}
			r := httptest.NewRequestWithContext(t.Context(), method, c.path, nil)
			r.Header.Set("Accept-Encoding", "gzip, br")
			if c.own != "" {
				r.Header.Set("Accept-Encoding", c.own)
			}
			if c.site != "" {
				r.Header.Set("Sec-Fetch-Site", c.site)
			}
			if name, value, ok := strings.Cut(c.header, ": "); ok {
				r.Header.Set(name, value)
			}
			w := httptest.NewRecorder()
			c.mux.ServeHTTP(w, r)
			if got := w.Header().Get("Content-Encoding") == "gzip"; got != c.packed {
				t.Fatal("compressed:", got, w.Code, w.Header())
			}
			if vary := strings.Join(w.Header().Values("Vary"), ","); c.mux == on && c.path == "/page" && (!strings.Contains(vary, "Accept-Encoding") || !strings.Contains(vary, "Sec-Fetch-Site")) {
				t.Error("a cache could mix the answers", vary)
			}
			if method == http.MethodHead && w.Header().Get("Content-Length") != "" {
				t.Error("gave the length of another answer", w.Header())
			}
			if !c.packed {
				return
			}
			small := w.Body.Len()
			unpacked, err := gzip.NewReader(w.Body)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(unpacked)
			if err != nil || small*4 > len(body) || c.path == "/page" && string(body) != string(family) {
				t.Error(small, len(body), err)
			}
			if w.Header().Get("Accept-Ranges") != "" {
				t.Error(w.Header())
			}
		})
	}
}

// A browser that keeps a page asks again with the tag it got.
func TestCompressRevalidates(t *testing.T) {
	t.Parallel()
	mux := packedPages(true)
	get := func(tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/page", nil)
		r.Header.Set("Accept-Encoding", "gzip")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	tag := get(`"other"`).Header().Get("ETag")
	if again := get(tag); !strings.HasPrefix(tag, `W/"`) || again.Code != http.StatusNotModified || again.Body.Len() != 0 || again.Header().Get("Content-Encoding") != "" || again.Header().Get("ETag") != tag {
		t.Error(tag, again.Code, again.Header())
	}
}

// The setting must not change an answer that is never compressed.
func TestCompressLeavesOthersAlone(t *testing.T) {
	t.Parallel()
	on, off := packedPages(true), packedPages(false)
	for _, path := range []string{"/image", "/short", "/sensitive", "/encoded", "/public", "/trailer"} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			serve := func(mux *http.ServeMux, tag string) http.Header {
				r := httptest.NewRequestWithContext(t.Context(), method, path, nil)
				r.Header.Set("Accept-Encoding", "gzip")
				r.Header.Set("Sec-Fetch-Site", "same-origin")
				if tag != "" {
					r.Header.Set("If-None-Match", tag)
				}
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, r)
				return w.Header()
			}
			want := serve(off, "")
			if got := serve(on, ""); !maps.EqualFunc(got, want, slices.Equal) {
				t.Errorf("%s %s: got %v, want %v", method, path, got, want)
			}
			if tag := want.Get("ETag"); tag != "" {
				if got, want := serve(on, tag), serve(off, tag); !maps.EqualFunc(got, want, slices.Equal) {
					t.Errorf("%s %s again: got %v, want %v", method, path, got, want)
				}
			}
		}
	}
}

// Every engine must say when another site makes the request.
func TestBrowsersCompress(t *testing.T) {
	encodings := make(chan string, 10)
	pages := packedPages(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages.ServeHTTP(w, r)
		if r.URL.Path == "/page" {
			encodings <- r.URL.RawQuery + ":" + w.Header().Get("Content-Encoding")
		}
	}))
	defer server.Close()
	browsertest.Run(t, "testdata/compress.mjs", server.URL)
	close(encodings)
	var got []string
	for encoding := range encodings {
		got = append(got, encoding)
	}
	if want := "typed:gzip link:gzip fetch: frame:"; strings.Join(got, " ") != want {
		t.Errorf("got %v, want %s", got, want)
	}
}
