package web_test

import (
	"bytes"
	"context"
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/web"
)

func TestPrivateFormResponse(t *testing.T) {
	handler := web.Forms(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := web.Send(r.Context(), w, func(out http.ResponseWriter) error {
			web.ServePrivate(out, r, web.HTML, []byte("item"))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}))
	var tag string
	for _, status := range []int{200, 304} {
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/products/1", nil)
		if tag != "" {
			r.Header.Set("If-None-Match", tag)
		}
		handler.ServeHTTP(w, r)
		h := w.Result().Header
		tag = h.Get("ETag")
		if w.Code != status || tag == "" || !slices.Equal(h.Values("Cache-Control"), []string{"private, no-cache"}) {
			t.Errorf("status=%d cache=%q", w.Code, h.Values("Cache-Control"))
		}
	}
}

func TestPrivateResponse(t *testing.T) {
	store, err := web.NewFlashStore[string]("notice", time.Minute, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	issue := httptest.NewRecorder()
	var notice web.FlashMessages[string]
	notice.Set("notice", "Tea & coffee")
	if err := store.Commit(issue, httptest.NewRequestWithContext(t.Context(), "POST", "/", nil), &notice); err != nil {
		t.Fatal(err)
	}
	cookie := issue.Result().Cookies()[0]
	serve := func(source, tag string, flash bool, status int, body string) string {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/products/1", nil)
		if tag != "" {
			r.Header.Set("If-None-Match", tag)
		}
		if flash {
			r.AddCookie(cookie)
		}
		page := template.Must(template.New("show").Parse(source))
		w := httptest.NewRecorder()
		w.Header().Add("Vary", "Accept")
		err := web.Send(r.Context(), w, func(out http.ResponseWriter) error {
			messages := store.Load(r)
			value, _ := messages.Get("notice")
			if err := store.Commit(out, r, messages); err != nil {
				return err
			}
			var b bytes.Buffer
			if err := page.Execute(&b, value); err != nil {
				return err
			}
			out.Header().Add("Vary", "Turbo-Frame")
			web.ServePrivate(out, r, web.HTML, b.Bytes())
			return nil
		})
		got := w.Header().Get("ETag")
		if err != nil || w.Code != status || w.Body.String() != body || got == "" || !slices.Equal(w.Header().Values("Vary"), []string{"Accept", "Turbo-Frame"}) {
			t.Fatalf("got %v %d %q %v", err, w.Code, w.Body.String(), w.Header())
		}
		cookies := w.Result().Cookies()
		if flash && (len(cookies) != 1 || cookies[0].MaxAge >= 0) || !flash && len(cookies) != 0 {
			t.Fatal("wrong notice lifetime")
		}
		return got
	}
	const first = "Item {{.}}"
	base := serve(first, "", false, 200, "Item ")
	serve(first, base, false, 304, "")
	withNotice := serve(first, base, true, 200, "Item Tea &amp; coffee")
	serve(first, withNotice, true, 304, "")
	serve(first, withNotice, false, 200, "Item ")
	serve("Product {{.}}", base, false, 200, "Product ")
}

// Compare what the browser receives. Recorder.Header still exposes the
// mutable map even after the response has started.
func TestBufferedHeaders(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		render := func(w http.ResponseWriter) error {
			h := w.Header()
			h.Add("Set-Cookie", "first=1")
			h.Del("X-Default")
			if explicit {
				w.WriteHeader(201)
			}
			if _, err := io.WriteString(w, "ok"); err != nil {
				return err
			}
			h["Set-Cookie"][0] = "changed=2"
			w.Header().Add("Set-Cookie", "late=3")
			return nil
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("Set-Cookie", "outer=0")
			w.Header().Set("X-Default", "outer")
			if r.URL.Path == "/direct" {
				if err := render(w); err != nil {
					t.Error(err)
				}
				return
			}
			if err := web.Send(r.Context(), w, render); err != nil {
				t.Error(err)
			}
		}))
		t.Cleanup(server.Close)
		for _, path := range []string{"/direct", "/staged"} {
			req, requestErr := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+path, nil)
			if requestErr != nil {
				t.Fatal(requestErr)
			}
			res, err := server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(res.Body)
			if closeErr := res.Body.Close(); closeErr != nil {
				t.Error(closeErr)
			}
			want := 200
			if explicit {
				want = 201
			}
			if err != nil || res.StatusCode != want || res.Header.Get("X-Default") != "" || string(body) != "ok" || !slices.Equal(res.Header.Values("Set-Cookie"), []string{"outer=0", "first=1"}) {
				t.Errorf("%s explicit=%v: %d %s %v %v", path, explicit, res.StatusCode, body, res.Header, err)
			}
		}
	}
}

func TestBodylessResponse(t *testing.T) {
	for _, status := range []int{204, 205, 304} {
		w := httptest.NewRecorder()
		err := web.Send(t.Context(), w, func(out http.ResponseWriter) error {
			out.Header().Add("Set-Cookie", "notice=sent")
			out.WriteHeader(status)
			if n, err := out.Write(nil); n != 0 || err != nil {
				t.Fatal(n, err)
			}
			// Even a helper that ignores its write error cannot publish the cookie.
			if n, err := io.WriteString(out, "unexpected"); n != 0 || !errtree.Exact(err, http.ErrBodyNotAllowed) {
				t.Errorf("%d write: %d %v", status, n, err)
			}
			return nil
		})
		w.WriteHeader(500)
		if !errtree.Exact(err, http.ErrBodyNotAllowed) || w.Code != 500 || w.Body.Len() != 0 || len(w.Result().Cookies()) != 0 {
			t.Errorf("%d leaked response: %v %v", status, w, err)
		}
	}
}

func TestBufferedStatus(t *testing.T) {
	for _, status := range []int{0, 103, 204, 205, 304, 1000} {
		w := httptest.NewRecorder()
		err := web.Send(t.Context(), w, func(out http.ResponseWriter) error {
			out.Header().Set("X-Test", "staged")
			if status != 0 {
				out.WriteHeader(status)
			}
			return nil
		})
		if status == 103 || status == 1000 {
			w.WriteHeader(500)
			if err == nil || w.Code != 500 || w.Header().Get("X-Test") != "" {
				t.Errorf("published status %d: %v", status, err)
			}
			continue
		}
		if status == 0 {
			status = 200
		}
		if err != nil || w.Code != status || w.Header().Get("X-Test") != "staged" {
			t.Errorf("status %d: %v %v", status, w, err)
		}
	}
}

// HEAD uses the GET handler. The transport suppresses the body after
// computing the representation length, which a recorder cannot exercise.
func TestHeadRequest(t *testing.T) {
	for _, protocol := range []int{1, 2} {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /item", func(w http.ResponseWriter, r *http.Request) {
			if err := web.Send(r.Context(), w, web.RenderText("stock", http.StatusOK)); err != nil {
				t.Errorf("HEAD delivery: %v", err)
			}
		})
		server := httptest.NewUnstartedServer(mux)
		server.EnableHTTP2 = protocol == 2
		server.StartTLS()
		t.Cleanup(server.Close)
		req, requestErr := http.NewRequestWithContext(t.Context(), http.MethodHead, server.URL+"/item", nil)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		if err != nil || resp.ProtoMajor != protocol || resp.StatusCode != 200 || resp.ContentLength != 5 || len(body) != 0 {
			t.Errorf("HTTP/%d HEAD: %s %s length=%d body=%q err=%v", protocol, resp.Proto, resp.Status, resp.ContentLength, body, err)
		}
	}
}

func TestHeadResponse(t *testing.T) {
	for _, code := range []int{0, 103, 199, 200, 201, 204, 205, 304, 403, 422, 503, 599, 600} {
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/messages", nil)
		err := web.Dispatch(w, r, web.Controller{}, func(c *web.Controller, _ context.Context) (web.Response, error) {
			c.Header().Set("Location", "/messages/1")
			return web.Head(code), nil
		})
		if code < 200 || code > 599 {
			w.WriteHeader(500)
			if err == nil || w.Code != 500 || w.Header().Get("Location") != "" {
				t.Errorf("published invalid status %d: %v", code, err)
			}
			continue
		}
		h := w.Result().Header
		if err != nil || w.Code != code || h.Get("Location") != "/messages/1" || h.Get("Content-Type") != "" || w.Body.Len() != 0 {
			t.Errorf("Head(%d): %v, %v", code, w, err)
		}
	}
}
