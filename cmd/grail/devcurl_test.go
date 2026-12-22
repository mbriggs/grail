package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Run the command in a real shell: quoting is the part that can do harm.
func TestCurlRepeatsRequest(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"sh", "curl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	hostile := `it's "$(touch pwned)" ` + "`touch pwned`; & é"
	requests := make(chan *http.Request, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		// #nosec G120 -- The body is limited above.
		if err := r.ParseMultipartForm(1 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
			t.Error(err)
		}
		requests <- r
	}))
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "http://")
	form := func(value string) []field {
		return []field{{Name: "id", Value: "1", From: "path"}, {Name: "product[name]", Value: value, From: "form"}, {Name: "token", Value: filteredText, From: "form"}}
	}
	for name, tc := range map[string]struct{ media, value string }{
		"form":      {"application/x-www-form-urlencoded", hostile},
		"controls":  {"application/x-www-form-urlencoded", "one\r\ntwo\x03\x1b[201~ " + hostile},
		"multipart": {"multipart/form-data", hostile},
	} {
		info := &requestInfo{
			Method: "PATCH", Parameters: form(tc.value), Cookies: []field{{Name: "a", Value: filteredText}, {Name: "b", Value: filteredText}},
			Headers: []field{{Name: "Accept", Value: "text/html"}, {Name: "Host", Value: "wrong"}, {Name: "X-Empty"}, {Name: "X-Odd", Value: hostile}},
		}
		command := info.curl(server.URL+"/shops/[FILTERED]?q=it%27s", tc.media, true)
		dir := t.TempDir()
		// #nosec G204 -- This runs the command under test against a local server.
		cmd := exec.CommandContext(t.Context(), "sh", "-c", command+" --silent --show-error --max-time 10 --noproxy '*'")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s\n%s", name, err, out, command)
		}
		got := <-requests
		if got.Method != "PATCH" || got.URL.Path != "/shops/[FILTERED]" || got.URL.Query().Get("q") != "it's" || got.Host != host {
			t.Errorf("%s: %s %s %s", name, got.Method, got.URL, got.Host)
		}
		if got.PostForm.Get("product[name]") != tc.value || got.PostForm.Get("token") != filteredText || got.PostForm.Has("id") {
			t.Errorf("%s: sent %q", name, got.PostForm)
		}
		if got.Header.Get("X-Odd") != hostile || got.Header.Values("X-Empty") == nil || got.Header.Get("Cookie") != "a=[FILTERED]; b=[FILTERED]" {
			t.Errorf("%s: %q", name, got.Header)
		}
		if strings.ContainsAny(command, "\x03\x1b\r") {
			t.Errorf("%s: a control character reached the clipboard: %q", name, command)
		}
		if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
			t.Errorf("%s: a value ran in the shell: %s %v", name, files, err)
		}
	}
}

func TestCurlNeedsWholeBody(t *testing.T) {
	t.Parallel()
	command := func(media, body string, header ...string) string {
		method := "POST"
		if body == "get=1" {
			method = "GET"
		}
		r := httptest.NewRequestWithContext(t.Context(), method, "http://localhost/x", strings.NewReader(body))
		r.Header.Set("Content-Type", media)
		for i := 0; i < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		r = remember(r, r)
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Fatal(err)
		}
		return describeRequest(&http.Response{Request: r}, "").Curl
	}
	unreadable := func(query string) string {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "http://localhost/x?"+query, nil)
		return describeRequest(&http.Response{Request: remember(r, r)}, "").Curl
	}
	mixed := httptest.NewRequestWithContext(t.Context(), "POST", "http://localhost/x?q=%zz", strings.NewReader("a=1"))
	mixed.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	seen := remember(mixed, mixed)
	if _, err := io.Copy(io.Discard, seen.Body); err != nil {
		t.Fatal(err)
	}
	if got := describeRequest(&http.Response{Request: seen}, ""); got.Curl != "" || !strings.Contains(got.Note, "query") {
		t.Errorf("%+v", got)
	}
	const form = "application/x-www-form-urlencoded"
	if got := command(form, "a=1&b="); got != "curl 'http://localhost/x' \\\n  -X 'POST' \\\n  --data-urlencode 'a=1' \\\n  --data-urlencode 'b='" {
		t.Error(got)
	}
	file := "--x\r\nContent-Disposition: form-data; name=\"image\"; filename=\"a \\\"b.png\"\r\n\r\nbytes\r\n--x--\r\n"
	if got := command("multipart/form-data; boundary=x", file); !strings.Contains(got, `-F 'image=@"a \"b.png"'`) {
		t.Error(got)
	}
	if got := command("multipart/form-data; boundary=x", strings.Replace(file, "\r\n\r\n", "\r\nContent-Type: image/png\r\n\r\n", 1)); !strings.Contains(got, `b.png";type=image/png'`) {
		t.Error("lost the upload's type", got)
	}
	for _, tc := range []struct{ body, want string }{
		{"get=1", "-X 'GET'"}, {"=hello", "--data-raw '=hello'"}, {"", "-H 'Content-Type: " + form + "'"},
	} {
		if got := command(form, tc.body); !strings.Contains(got, tc.want) {
			t.Errorf("%q: missing %s in %s", tc.body, tc.want, got)
		}
	}
	if got := command(form, "a=1", "Origin", "http://localhost", "User-Agent", "Browser", "Sec-Fetch-Site", "same-origin", "Sec-Ch-Ua", "x", "Accept-Encoding", "gzip"); !strings.Contains(got, "Origin: http") ||
		!strings.Contains(got, "User-Agent: Browser") || !strings.Contains(got, "Sec-Fetch-Site: same-origin") || strings.Contains(got, "Sec-Ch") || strings.Contains(got, "gzip") {
		t.Error("changed what the app can see", got)
	}
	for name, got := range map[string]string{
		"header":   command(form, "a=1", "X-Long", strings.Repeat("x", maxValue+1)),
		"tab":      command(form, "a=1", "X-Tab", "a\tb"),
		"stdin":    command("multipart/form-data; boundary=x", strings.ReplaceAll(file, `a \"b.png`, "-")),
		"query":    unreadable("q=%zz&page=2"),
		"semi":     unreadable("a=1;b=2"),
		"empty":    command("multipart/form-data; boundary=x", "--x--\r\n"),
		"json":     command("application/json", "{}"),
		"text":     command("", "body"),
		"long":     command(form, "a="+strings.Repeat("b", maxValue+1)),
		"cut":      command(form, "a="+strings.Repeat("b", 2*maxFormCopy)),
		"many":     command(form, strings.Repeat("a=1&", maxFields+1)),
		"unquoted": command("multipart/form-data; boundary=x", strings.ReplaceAll(file, "image", "im\x03age")),
	} {
		if got != "" {
			t.Errorf("%s: offered %s", name, got)
		}
	}
}
