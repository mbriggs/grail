package web_test

import (
	"cmp"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web"
)

var rejected = []string{
	"", "products", "../products", "https://shop.test/products", "//shop.test", "///other.test",
	`/\other.test`, "/%5cother.test", "/%2Fother.test", "/../x", "/a/%2e%2E//other.test",
	"/x\r\nX-Test: yes", "/x%0D%0AX-Test:yes", "/x%00?y=1", "/x?y=\t", "/x#%7f", "/x\t", "/%", "/%ff",
}

func TestRedirect(t *testing.T) {
	if err := new(web.Controller).Redirect("/")(httptest.NewRecorder()); err == nil {
		t.Fatal("selected a method-based redirect without a request")
	}
	for _, target := range rejected {
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(t.Context(), "POST", "https://shop.test/", nil)
		err := web.Send(r.Context(), w, func(out http.ResponseWriter) error {
			out.Header().Add("Set-Cookie", "notice=created")
			return (&web.Controller{Request: r}).Redirect(target)(out)
		})
		w.WriteHeader(http.StatusBadRequest)
		if err == nil || w.Code != 400 || len(w.Header()) != 0 || w.Body.Len() != 0 {
			t.Errorf("target %q: %v %v", target, err, w)
		}
	}
	for _, tc := range []struct {
		method       string
		status, want int
	}{
		{"GET", 0, 302}, {"HEAD", 0, 302}, {"POST", 0, 303}, {"PATCH", 0, 303}, {"DELETE", 0, 303}, {"POST", 302, 302}, {"POST", 307, 307}, {"POST", 200, 0},
	} {
		for _, target := range []string{"/", "/products/3?from=%2Ffoo#details", "/a%20b", "/search?q=https%3A%2F%2Fother.test", "/items#part/../section", "/rooms/1?q=a%5Cb", "/items#a%5Cb"} {
			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(t.Context(), tc.method, "/", nil)
			err := (&web.Controller{Request: r}).Redirect(target, tc.status)(w)
			if tc.want == 0 {
				if err == nil || w.Header().Get("Location") != "" {
					t.Error("accepted non-redirect status")
				}
			} else if err != nil || w.Code != tc.want || w.Header().Get("Location") != target {
				t.Errorf("%v %s: %v %d %q", tc, target, err, w.Code, w.Header().Get("Location"))
			}
		}
	}
}

func TestRedirectStatus(t *testing.T) {
	w := httptest.NewRecorder()
	if err := new(web.Controller).Redirect("/", 301, 302)(w); err == nil || w.Header().Get("Location") != "" {
		t.Fatal("accepted two redirect statuses")
	}

	const path = "/rooms/7?q=a%2Fb#part/../note"
	for _, status := range []int{301, 302, 303, 307, 308} {
		w := httptest.NewRecorder()
		err := web.Send(t.Context(), w, new(web.Controller).Redirect(path, status))
		if err != nil || w.Code != status || w.Header().Get("Location") != path || w.Body.Len() != 0 {
			t.Fatalf("redirect %d: %v, got %v", status, err, w)
		}
	}
	check := func(path string, status int) {
		t.Helper()
		w := httptest.NewRecorder()
		err := web.Send(t.Context(), w, func(out http.ResponseWriter) error {
			out.Header().Add("Set-Cookie", "notice=created")
			return new(web.Controller).Redirect(path, status)(out)
		})
		w.WriteHeader(400)
		if err == nil || w.Code != 400 || len(w.Header()) != 0 || w.Body.Len() != 0 {
			t.Fatalf("redirect %d to %q: %v, got %v", status, path, err, w)
		}
	}
	for _, target := range rejected {
		check(target, 302)
	}
	for _, status := range []int{0, 200, 304, 400} {
		check(path, status)
	}
}

// grail:cross runs this comparison in all three browser engines.
func TestBrowserRedirect(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	handler, err := web.TrustProxies(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !web.IsHTTPS(r) {
			http.Error(w, "proxy missing", 500)
			return
		}
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			testcases.WriteString(t, w, "<p>redirect</p>")
		case "/arrived":
			testcases.WriteString(t, w, r.Method)
		case "/staged":
			target := r.URL.Query().Get("to")
			err := web.Dispatch(w, r, web.Controller{}, func(c *web.Controller, _ context.Context) (web.Response, error) {
				if r.URL.Query().Has("found") {
					return c.Redirect(target, http.StatusFound), nil
				}
				return c.Redirect(target), nil
			})
			if err != nil {
				http.Error(w, "invalid", 400)
			}
		case "/go":
			status := 0
			if r.URL.Query().Has("found") {
				status = http.StatusFound
			}
			if err := (&web.Controller{Request: r}).Redirect(r.URL.Query().Get("to"), status)(w); err != nil {
				http.Error(w, "invalid", 400)
			}
		default:
			http.NotFound(w, r)
		}
	}), "127.0.0.1/32")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var targets []string
	for _, s := range rejected {
		targets = append(targets, url.QueryEscape(s))
	}
	if out, err := testcases.Node(ctx, "testdata/redirect.mjs", server.URL, strings.Join(targets, "&")).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func TestRedirectToLogin(t *testing.T) {
	const login = "/session/new"
	const home = "/session"
	const nested = "/rooms/a%2Fb?tag=one%20two&tag=%2B&return_to=/other"
	for _, tc := range []struct {
		method, path string
		want         string
		status       int
	}{
		{method: "GET", path: home, status: 302, want: ""},
		{method: "GET", path: home + "?tab=security", status: 302, want: home + "?tab=security"},
		{method: "GET", path: nested, status: 302, want: nested},
		{method: "GET", path: "/%2Fother", status: 302, want: ""},
		{method: "HEAD", path: nested, status: 302, want: ""},
		{method: "POST", path: nested, status: 303, want: ""},
	} {
		c := web.Controller{Request: httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)}
		w := httptest.NewRecorder()
		want := login
		if tc.want != "" {
			want += "?return_to=" + url.QueryEscape(tc.want)
		}
		err := c.RedirectToLogin(login, home)(w)
		if err != nil || w.Code != tc.status || w.Header().Get("Location") != want {
			t.Fatalf("%s %s: %d %v %v", tc.method, tc.path, w.Code, w.Header(), err)
		}
		c.Request = httptest.NewRequestWithContext(t.Context(), "GET", want, nil)
		if got := c.ReturnTo(home); got != cmp.Or(tc.want, home) {
			t.Errorf("%s %s returned to %q", tc.method, tc.path, got)
		}
	}
	c := web.Controller{Request: httptest.NewRequestWithContext(t.Context(), "GET", nested, nil)}
	for _, path := range []string{"//other", "/login#part", "/login?return_to=/other"} {
		w := httptest.NewRecorder()
		if err := c.RedirectToLogin(path, home)(w); err == nil || w.Header().Get("Location") != "" {
			t.Errorf("accepted login path %q", path)
		}
	}
}

func TestLoginSubmission(t *testing.T) {
	const first = `/rooms/1?q=%22tea+coffee%22&sort=desc`
	const second = "/rooms/2?section=mentions"
	forms := web.FormProtection{}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		render := func() url.Values {
			t.Helper()
			c := web.Controller{Request: r}
			form, err := c.LoginSubmission("/session", "/home")
			if err != nil || form.Action != "/session" || form.Method != "post" {
				t.Fatal(form.Action, form.Method, err)
			}
			fields := parseButton(t, "<form>"+string(form.Hidden)+"</form>").values
			if fields.Get("authenticity_token") != web.Token(r) || fields.Has("_method") {
				t.Fatal("lost login POST or token")
			}
			return fields
		}
		tab := func(path string) url.Values {
			r.URL.RawQuery = "return_to=" + url.QueryEscape(path)
			return render()
		}
		a, b := tab(first), tab(second)
		if a.Get("return_to") != first || b.Get("return_to") != second {
			t.Fatal("each login form needs its own destination")
		}
		r.Method, r.PostForm = "POST", a
		retry := render()
		if retry.Get("return_to") != first || len(retry["return_to"]) != 1 {
			t.Fatal("retry lost the original tab's destination")
		}
		delete(r.PostForm, "return_to")
		if render().Has("return_to") {
			t.Fatal("missing body destination picked up another tab's query")
		}
		for _, values := range [][]string{nil, {first, second}, {"//other.example"}} {
			r.PostForm["return_to"] = values
			if fields := render()["return_to"]; len(fields) != 1 || fields[0] != "/home" {
				t.Fatal("login form did not replace an invalid destination with the local fallback")
			}
		}
		if form, err := (&web.Controller{Request: r}).LoginSubmission("//other.example", "/home"); err == nil || form.Hidden != "" {
			t.Fatal("accepted a non-local login action")
		}
	}))
	forms.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), "GET", "/session/new", nil))
}

func TestReturnTo(t *testing.T) {
	const destination = "/rooms/1?q=a%5Cb&sort=desc#last"
	query := "return_to=" + url.QueryEscape(destination)
	for _, tc := range []struct {
		method, query string
		want          string
		body          []string
	}{
		{method: "GET", query: query, body: nil, want: destination},
		{method: "HEAD", query: query, body: nil, want: destination},
		{method: "GET", query: query + "&return_to=/other", body: nil, want: "/home"},
		{method: "GET", query: query + "&return_to=%zz", body: nil, want: "/home"},
		{method: "GET", query: "return_to=%2F%252fevil", body: nil, want: "/home"},
		{method: "POST", query: query, body: nil, want: "/home"},
		{method: "POST", query: "return_to=/other", body: []string{destination}, want: destination},
		{method: "POST", query: "", body: []string{destination, destination}, want: "/home"},
		{method: "POST", query: "", body: []string{"//evil"}, want: "/home"},
	} {
		r := httptest.NewRequestWithContext(t.Context(), tc.method, "/session?"+tc.query, nil)
		r.PostForm = url.Values{"return_to": tc.body}
		c := web.Controller{Request: r}
		if got := c.ReturnTo("/home"); got != tc.want {
			t.Errorf("%+v: got %q", tc, got)
		}
	}
	c := web.Controller{Request: httptest.NewRequestWithContext(t.Context(), "GET", "/session/new", nil)}
	for _, target := range rejected {
		c.Request.URL.RawQuery = "return_to=" + url.QueryEscape(target)
		if got := c.ReturnTo(target); got != "/" {
			t.Errorf("accepted %q as %q", target, got)
		}
	}
}

func TestAbsoluteURL(t *testing.T) {
	c := web.Controller{Request: httptest.NewRequestWithContext(t.Context(), "GET", "https://[::1]:8443/", nil)}
	for _, target := range rejected {
		if got := c.AbsoluteURL(target); got != "" {
			t.Errorf("accepted %q as %q", target, got)
		}
	}
	const path = "/files/a%2Fb%20c?q=%2F%5C#part%20two"
	if got := c.AbsoluteURL(path); got != "https://[::1]:8443"+path {
		t.Fatal(got)
	}
	for _, host := range []string{"", "a@b", "a/b", "a?b", "a#b", ":80", "a\r\nx: y"} {
		c.Request.Host = host
		if got := c.AbsoluteURL("/"); got != "" {
			t.Errorf("host %q produced %q", host, got)
		}
	}
	h, err := web.TrustProxies(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := web.Controller{Request: r}
		w.Header().Set("Location", c.AbsoluteURL("/rooms/1"))
	}), "10.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	for peer, scheme := range map[string]string{"10.0.0.1:1234": "https", "192.0.2.1:1234": "http"} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "http://chat.test:8080/", nil)
		r.RemoteAddr = peer
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-Host", "other.test")
		r.Header.Set("X-Forwarded-For", "192.0.2.2")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if got := w.Header().Get("Location"); got != scheme+"://chat.test:8080/rooms/1" {
			t.Fatal(peer, w.Code, got)
		}
	}
}

func TestBackPath(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), "GET", "https://shop.example/products/42", nil)
	c := web.Controller{Request: r}
	for _, tc := range []struct{ ref, want string }{
		{"https://shop.example/products?q=a%2Fb&page=2", "/products?q=a%2Fb&page=2"},
		{"https://shop.example/products/42?edit=true", "/products"},
		{"https://shop.example:8443/orders", "/products"},
		{"https://user@shop.example/orders", "/products"},
		{"https://shop.example//other.example/", "/products"},
		{"http://shop.example/orders", "/products"},
		{"/orders", "/products"},
		{"%", "/products"},
	} {
		r.Header.Set("Referer", tc.ref)
		if got := c.BackPath("/products"); got != tc.want {
			t.Errorf("from %q got %q, want %q", tc.ref, got, tc.want)
		}
	}
	r.Header["Referer"] = []string{"https://shop.example/a", "https://shop.example/b"}
	if got := c.BackPath("//other.example"); got != "/" {
		t.Fatal(got)
	}
}
