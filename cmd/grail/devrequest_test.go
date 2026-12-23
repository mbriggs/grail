package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/deverror"
	"github.com/mbriggs/grail/web"
)

func TestErrorPageRequest(t *testing.T) {
	t.Parallel()
	public := http.NewServeMux() // These routes need no form token.
	public.HandleFunc("POST /shops/{shop}/invites/{token}/files/{path...}", func(w http.ResponseWriter, r *http.Request) {
		if data, err := io.ReadAll(r.Body); err != nil || int64(len(data)) != r.ContentLength {
			t.Error("the app got a different body", len(data), r.ContentLength, err)
		}
		w.Header().Set("Set-Cookie", "cart=cookie-private")
		web.Failure(w, r, errors.New("broken"))
	})
	h := causeServer(t, web.App{Public: public}, http.NewServeMux())
	post := func(media, body string) string {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "POST", "http://localhost:3000/shops/a%2Fb/invites/path-private/files/x/y.txt?page=2&reset_token=query-private", strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:5000"
		for name, value := range map[string]string{
			"Accept": "text/html", "Sec-Fetch-Site": "same-origin", "Content-Type": media, "Cookie": "session=cookie-private",
			"Authorization": "Bearer header-private", "Referer": "http://u:userinfo-private" + "@localhost/shops/invites/path-private/x?token=referer-private&tab=1#code=fragment-private", "X-Custom": "<b>shown</b>",
		} {
			r.Header.Set(name, value)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		page := w.Body.String()
		if w.Code != 500 || strings.Contains(page, "-private") || strings.Contains(page, deverror.Token) || strings.Contains(page, "<b>shown") {
			t.Fatal(w.Code, page)
		}
		return page
	}
	has := func(page string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			if !strings.Contains(page, want) {
				t.Errorf("missing %q in %s", want, page)
			}
		}
	}
	page := post("application/x-www-form-urlencoded", "product%5Bname%5D=Mug+%3Cb%3E&password=form-private&blank=")
	has(page, `shop <span class="from">path</span></th><td>a/b</td>`, "<td>x/y.txt</td>", "<td>2</td>", "product[name]", "Mug &lt;b&gt;",
		"[FILTERED]", ">empty<", "X-Custom", "&lt;b&gt;shown", "tab=1", "localhost:3000", "Set-Cookie", "returned 500")
	for _, body := range []string{"a=1", "", "a=" + strings.Repeat("b", maxFormCopy-2)} {
		if page := post("application/x-www-form-urlencoded", body); strings.Contains(page, "may be missing") || strings.Contains(page, "not a form") {
			t.Error("doubted a complete form of", len(body))
		}
	}
	has(post("application/x-www-form-urlencoded", "a="+strings.Repeat("é", maxValue)), "é [truncated]")

	const multi = "--x\r\nContent-Disposition: form-data\r\n\r\nunnamed-private\r\n--x\r\n" +
		"Content-Disposition: form-data; name=\"note\"\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\ncaf=C3=A9\r\n" +
		"--x\r\nContent-Disposition: form-data; name=\"title\"\r\n\r\nPhoto\r\n--x\r\n" +
		"Content-Disposition: form-data; name=\"image\"; filename=\"mug.png\"\r\nContent-Type: image/png\r\n\r\nfile-private\r\n--x--\r\n"
	has(post("multipart/form-data; boundary=x", multi), "Photo", "café", `image <span class="from">file</span></th><td>mug.png</td>`)
	has(post("application/x-www-form-urlencoded", "first=1&big="+strings.Repeat("a", 2*maxFormCopy)), "may be missing", "[truncated]")
	has(post("application/x-www-form-urlencoded", strings.Repeat("a=1&", maxFields+1)), "too many parameters")
	has(post("application/json", `{"password":"json-private"}`), "not a form")
}

// The app can answer before the transport reads the end of the body.
func TestAnswerBeforeBodyEnd(t *testing.T) {
	t.Parallel()
	const body = "a=1&b=2"
	for _, tc := range []struct {
		name         string
		length, read int64
		whole        bool
	}{
		{"every declared byte", int64(len(body)), int64(len(body)), true},
		{"part of the body", int64(len(body)), 3, false},
		{"no declared length", -1, int64(len(body)), false},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "http://localhost/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.ContentLength = tc.length
		r = remember(r, r)
		if _, err := io.ReadFull(r.Body, make([]byte, tc.read)); err != nil {
			t.Fatal(err)
		}
		info := describeRequest(&http.Response{Request: r}, "")
		if whole := !strings.Contains(info.Note, "may be missing"); whole != tc.whole {
			t.Errorf("%s: whole = %t, note %q", tc.name, whole, info.Note)
		}
	}
}

func TestFilterURL(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		"/reset/4fT9aQ2mZx81LkPw77Bn/edit?a=1": "/reset/[FILTERED]/edit?a=1",
		"/invites/short%2Fone/x":               "/invites/[FILTERED]/x",
		"http://localhost/products/12#top":     "http://localhost/products/12",
		"//example.com/products/12":            "//example.com/products/12",
		"myapp:callback-private":               filteredText,
		"/join/aB3d-Ef7h-Jk9m":                 "/join/[FILTERED]",
		"/a-long-article-title-about-mugs":     "/a-long-article-title-about-mugs",
		"http://[bad":                          filteredText,
	} {
		if got := filterURL(raw, map[string]bool{"short/one": true}); got != want {
			t.Errorf("%q: got %q, want %q", raw, got, want)
		}
	}
}

func TestDescribeRequestWithoutRoute(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequestWithContext(t.Context(), "GET", "http://localhost/reset/4fT9aQ2mZx81LkPw77Bn?a=1&b=%zz", nil)
	info := describeRequest(&http.Response{Request: remember(r, r)}, "")
	if info.Path != "/reset/[FILTERED]" || len(info.Parameters) != 1 || info.Note == "" {
		t.Errorf("%+v", info)
	}
}

func TestPrivateWildcard(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]string{
		"/files/":     "http://localhost/files/ab/x",
		"/files/ab/c": "http://localhost/files/[FILTERED]/x",
	} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "http://localhost"+path, nil)
		r.Header.Set("Referer", "http://localhost/files/ab/x")
		info := describeRequest(&http.Response{Request: remember(r, r)}, "GET /files/{token...}")
		if got := info.Headers[1]; got.Name != "Referer" || got.Value != want {
			t.Errorf("%s: %+v", path, got)
		}
	}
}
