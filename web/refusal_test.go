package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/deverror"
	"github.com/mbriggs/grail/internal/testcases"
)

// unreadBody fails if a refusal reads a form that nothing has checked.
type unreadBody struct{ t *testing.T }

func (b unreadBody) Read([]byte) (int, error) {
	b.t.Error("read the body of a refused form")
	return 0, io.EOF
}

func TestFormRefusals(t *testing.T) {
	t.Parallel()
	build := func(token string) http.Handler {
		mux := http.NewServeMux()
		page := func(w http.ResponseWriter, r *http.Request) { testcases.WriteString(t, w, Token(r)) }
		called := func(http.ResponseWriter, *http.Request) { t.Error("called a handler for a refused form") }
		mux.HandleFunc("GET /products", page)
		mux.HandleFunc("POST /products", called)
		mux.HandleFunc("PATCH /products/{id}", called)
		mux.HandleFunc("PATCH /reset/{token}", called)
		h, err := App{Forms: FormProtection{MaxMultipartBytes: 1 << 20}, Env: func(key string) string {
			if key == deverror.Env {
				return token
			}
			return ""
		}}.Handler(mux)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	development, production := build("run"), build("")
	w := httptest.NewRecorder()
	development.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/products", nil))
	cookie, token := w.Result().Cookies()[0], w.Body.String()

	const form = "application/x-www-form-urlencoded"
	const upload = "multipart/form-data; boundary=x"
	part := func(header, value string) string {
		return "--x\r\nContent-Disposition: form-data; " + header + "\r\n\r\n" + value + "\r\n"
	}
	file := part(`name="f"; filename="a.txt"`, "hi")
	field := func(value string) string { return part(`name="authenticity_token"`, value) }
	for _, tc := range []struct {
		name, path, media, body, origin, header string
		noCookie, unread                        bool
		problem, method, route, allow           string
	}{
		{name: "no token", path: "/products", media: form, body: "a=1", problem: noToken.problem, route: "POST /products"},
		{name: "old token", path: "/products", media: form, body: "authenticity_token=old", problem: wrongToken.problem, route: "POST /products"},
		{name: "wrong address", path: "/prodcts", media: form, body: "a=1", problem: noToken.problem, method: "POST"},
		{name: "wrong method", path: "/products/1", media: form, body: "a=1", problem: noToken.problem, method: "POST", allow: "PATCH"},
		{name: "method field", path: "/products/1", media: form, body: "_method=PATCH", problem: noToken.problem, route: "PATCH /products/{id}"},
		{name: "wrong method field", path: "/products/1", media: form, body: "_method=DELETE", problem: noToken.problem, method: "DELETE", allow: "PATCH"},
		{name: "no cookie", path: "/prodcts", media: form, noCookie: true, unread: true, problem: noFormCookie.problem, method: "POST"},
		// The form may have a _method field, so don't call its method wrong.
		{name: "unread method", path: "/reset/secret", media: form, noCookie: true, unread: true, problem: noFormCookie.problem},
		{name: "unread route", path: "/products", media: form, noCookie: true, unread: true, problem: noFormCookie.problem},
		{name: "empty token", path: "/products", media: upload, body: field("") + "--x--\r\n", problem: noToken.problem},
		{name: "old header", path: "/products", media: upload, header: "old", body: file + "--x--\r\n", problem: wrongToken.problem},
		{name: "JSON", path: "/products/1", media: "application/json", body: "{}", problem: noToken.problem, method: "POST", allow: "PATCH"},
		{name: "another origin", path: "/prodcts", media: form, unread: true, origin: "http://other.test", problem: otherOrigin(&http.Request{}).problem},
		{name: "route from another origin", path: "/products", media: "text/plain", unread: true, origin: "http://other.test", problem: otherOrigin(&http.Request{}).problem},
		{name: "file first", path: "/products", media: upload, body: file + field(token) + "--x--\r\n", problem: lateToken.problem},
		{name: "file without token", path: "/products", media: upload, body: file + "--x--\r\n", problem: lateToken.problem},
		{name: "late token", path: "/products", media: upload, body: part(`name="a"`, strings.Repeat("a", 65<<10)) + field(token) + "--x--\r\n", problem: lateToken.problem},
		{name: "upload without token", path: "/products", media: upload, body: part(`name="a"`, "1") + "--x--\r\n", problem: noToken.problem},
		{name: "upload with old token", path: "/products", media: upload, body: field("old") + "--x--\r\n", problem: wrongToken.problem},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			send := func(h http.Handler, sent string) (*httptest.ResponseRecorder, deverror.Detail, bool) {
				body := io.Reader(strings.NewReader(tc.body))
				if tc.unread {
					body = unreadBody{t}
				}
				r := httptest.NewRequestWithContext(t.Context(), "POST", tc.path, body)
				r.Header.Set("Content-Type", tc.media)
				r.Header.Set(deverror.Token, sent)
				if tc.origin != "" {
					r.Header.Set("Origin", tc.origin)
				}
				if tc.header != "" {
					r.Header.Set("X-CSRF-Token", tc.header)
				}
				if !tc.noCookie {
					r.AddCookie(cookie)
				}
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				d, ok := deverror.Take(w.Header())
				return w, d, ok
			}
			got, d, ok := send(development, "run")
			if !ok || d.Title != "Form refused" || d.Message != tc.problem || d.Help == "" || d.RequestID == "" {
				t.Fatalf("%v %+v", ok, d)
			}
			if d.Method != tc.method || d.Route != tc.route || d.Allow != tc.allow || len(d.Routes) != 4 {
				t.Errorf("%+v", d)
			}
			if strings.Contains(d.Help+d.Message, token) || got.Header().Get("Allow") != "" {
				t.Error("showed a token or changed the response")
			}
			want, _, explained := send(production, "run")
			_, _, guessed := send(development, "guess")
			if explained || guessed {
				t.Error("explained the refusal to another client")
			}
			if got.Code != 403 || want.Code != 403 || got.Body.String() != want.Body.String() {
				t.Errorf("%d %q, production has %d %q", got.Code, got.Body, want.Code, want.Body)
			}
		})
	}
}

func TestOtherOrigin(t *testing.T) {
	t.Parallel()
	if got := otherOrigin(&http.Request{}).Error(); got != "web: This form came from another address" {
		t.Error(got)
	}
	for origin, shown := range map[string]bool{
		"http://localhost:4000": true, "https://[::1]:3000": true, "": false, "null": false,
		"http://a`b.test": false, "http://\xff.test": false, "http://" + strings.Repeat("a", 300): false,
	} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "http://localhost:3000/", nil)
		r.Header.Set("Origin", origin)
		if help := otherOrigin(r).help; strings.Contains(help, "It came from") != shown || strings.Count(help, "`")%2 != 0 {
			t.Errorf("%q: %s", origin, help)
		}
	}
}
