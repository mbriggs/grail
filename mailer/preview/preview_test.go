package preview_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/preview"
	"golang.org/x/net/html"
)

// Same one-pixel PNG as the Rails multipart preview test.
const pixel = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABAQMAAAAl21bKAAAAA1BMVEWzIioca/JlAAAACklEQVQI12NgAAAAAgAB4iG8MwAAAABJRU5ErkJgggo="

func ticket(t *testing.T) mailer.Message {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(pixel)
	if err != nil {
		t.Fatal(err)
	}
	return mailer.Message{
		From: mail.Address{Address: "agent@desk.test"}, To: []mail.Address{{Address: "owner@desk.test"}}, Bcc: []mail.Address{{Address: "blind@desk.test"}},
		ID: "ticket-74@desk.test", Subject: "Private headers", Body: "Ticket <img src=/plain>",
		HTML: `<!doctype html><title>Ticket</title><script>document.title="executed"</script>
 <img src="cid:pixel@desk.test"><img SRC='CID:pixel@desk.test'>
 <img src="cid:absent@desk.test"><img src="/track"><p>src="cid:pixel@desk.test"</p>`,
		Attachments: []mailer.Attachment{
			{Name: "pixel.png", Type: "image/png", ContentID: "pixel@desk.test", Data: data},
			{Name: "download.txt", Type: "text/plain", Data: []byte("off-page")},
		},
	}
}

func serve(t testing.TB, h http.Handler, method, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), method, path, nil))
	return w
}

func sources(t *testing.T, body string) []string {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var result []string
	for n := range doc.Descendants() {
		if n.Type == html.ElementNode && n.Data == "img" {
			for _, a := range n.Attr {
				if a.Key == "src" {
					result = append(result, a.Val)
				}
			}
		}
	}
	return result
}

func TestPreview(t *testing.T) {
	m := ticket(t)
	original := ticket(t)
	h, err := preview.New(m)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"data:image/png;base64," + pixel, "data:image/png;base64," + pixel, "cid:absent@desk.test", "/track"}
	w := serve(t, h, "GET", "/?part=text/html")
	if w.Code != 200 || !slices.Equal(sources(t, w.Body.String()), want) {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, s := range []string{"off-page", "blind@desk.test", "Private headers", "download.txt"} {
		if strings.Contains(w.Body.String(), s) {
			t.Fatal("leaked metadata")
		}
	}
	if !strings.Contains(w.Body.String(), `src="cid:pixel@desk.test"`) && !strings.Contains(w.Body.String(), `src=&#34;cid:pixel@desk.test&#34;`) {
		t.Fatal("rewrote prose")
	}
	// MIME boundaries vary. Check the original inputs and emitted CID references.
	wire, err := m.Encode(time.Unix(0, 0))
	if err != nil || !reflect.DeepEqual(m, original) || !bytes.Contains(wire, []byte("cid:pixel@desk.test")) || bytes.Contains(wire, []byte("data:image/png")) {
		t.Fatal("delivery changed", err)
	}
	clear(m.Attachments[0].Data)
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			if got := serve(t, h, "GET", "/"); got.Body.String() != w.Body.String() {
				t.Error("preview changed")
			}
		})
	}
	group.Wait()
}

func TestPreviewParts(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		kind         string
		m            mailer.Message
		code         int
	}{
		{m: mailer.Message{Body: "one"}, method: "GET", path: "/", code: 200, kind: "text/plain"},
		{m: mailer.Message{Body: "one"}, method: "GET", path: "/?part=text/html", code: 404, kind: ""},
		{m: mailer.Message{HTML: "two"}, method: "GET", path: "/?part=text/plain", code: 404, kind: ""},
		{m: mailer.Message{HTML: "two"}, method: "HEAD", path: "/", code: 200, kind: "text/html"},
		{m: ticket(t), method: "HEAD", path: "/?part=text/plain", code: 200, kind: "text/plain"},
		{m: ticket(t), method: "GET", path: "/?part=application/octet-stream", code: 404, kind: ""},
		{m: ticket(t), method: "POST", path: "/", code: 405, kind: ""},
	} {
		h, err := preview.New(tc.m)
		if err != nil {
			t.Fatal(err)
		}
		w := serve(t, h, tc.method, tc.path)
		if w.Code != tc.code || !strings.HasPrefix(w.Header().Get("Content-Type"), tc.kind) || tc.method == "HEAD" && w.Body.Len() != 0 {
			t.Error(tc.method, tc.path, w.Code, w.Header(), w.Body.Len())
		}
	}
	for _, mutate := range []func(*mailer.Message){
		func(m *mailer.Message) { m.HTML = "" },
		func(m *mailer.Message) { m.Body = "\xff" },
		func(m *mailer.Message) { m.Attachments[0].ContentID = "invalid" },
		func(m *mailer.Message) { m.Attachments[0].Type = "bad;broken" },
		func(m *mailer.Message) { m.Attachments = append(m.Attachments, m.Attachments[0]) },
	} {
		m := ticket(t)
		mutate(&m)
		if h, err := preview.New(m); h != nil || err == nil {
			t.Fatal("accepted invalid preview")
		}
	}
	m := ticket(t)
	m.Attachments[0].Type = "image/svg+xml"
	m.HTML = template.HTML(`<img src="cid:pixel@desk.test">`)
	h, err := preview.New(m)
	if err != nil || strings.Contains(serve(t, h, "GET", "/").Body.String(), "base64") {
		t.Fatal("expanded unsupported attachment", err)
	}
}

func TestRailsInlinePreview(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	var args []string
	for _, pkg := range []string{"actionmailer", "activesupport", "actionview", "actionpack", "activejob", "activemodel"} {
		args = append(args, "-I"+filepath.Join(root, pkg, "lib"))
	}
	cmd := testcases.Ruby(t.Context(), append(args, "testdata/inline.rb")...)
	m := ticket(t)
	input, err := json.Marshal([]string{string(m.HTML), pixel})
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	h, err := preview.New(m)
	if err != nil {
		t.Fatal(err)
	}
	got := sources(t, serve(t, h, "GET", "/").Body.String())
	want := sources(t, string(out))
	if len(want) != 4 || !slices.Equal(got, want) {
		t.Fatal(got, want)
	}
}

func TestBrowserInlinePreview(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	var requests atomic.Int64
	tracker := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.WriteHeader(404) })
	external := httptest.NewServer(tracker)
	defer external.Close()
	m := ticket(t)
	// #nosec G203 -- Only the local httptest server supplies this fixture's origin.
	m.HTML += template.HTML(`<img src="` + external.URL + `/pixel">`)
	h, err := preview.New(m)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/ticket", h)
	index, err := preview.Index(map[string]mailer.Message{"Tea & coffee + milk": m})
	if err != nil {
		t.Fatal(err)
	}
	mux.Handle("/mail", index)
	mux.Handle("/", tracker)
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := testcases.Node(ctx, "testdata/preview.mjs", server.URL)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if requests.Load() != 0 {
		t.Fatal("unexpected image requests", requests.Load())
	}
}

func TestPreviewIndex(t *testing.T) {
	const label = "Tea & <coffee> + milk"
	messages := map[string]mailer.Message{
		label:   ticket(t),
		"plain": {Body: "plain only"},
		"html":  {HTML: "<b>HTML only</b>"},
	}
	index, err := preview.Index(messages)
	if err != nil {
		t.Fatal(err)
	}
	clear(messages)
	w := serve(t, index, "GET", "/mail")
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, "Tea &amp; &lt;coffee&gt; &#43; milk") || strings.Contains(body, "Private headers") || strings.Contains(body, "blind@") || strings.Count(body, "<a ") != 5 {
		t.Fatal(body)
	}
	if w.Header().Get("Cache-Control") != "private, no-store" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatal(w.Header())
	}
	for path, want := range map[string]string{
		"/mail?message=plain": "plain only",
		"/mail?message=html":  "HTML only",
		"/mail?message=Tea+%26+%3Ccoffee%3E+%2B+milk&part=text/plain": "Ticket <img src=/plain>",
	} {
		if got := serve(t, index, "GET", path); got.Code != 200 || !strings.Contains(got.Body.String(), want) {
			t.Error(path, got)
		}
	}
	for _, path := range []string{"/mail?message=missing", "/mail?message=plain&part=text/html", "/mail?message=plain&part=headers"} {
		if serve(t, index, "GET", path).Code != 404 {
			t.Error(path)
		}
	}
	if serve(t, index, "HEAD", "/mail").Body.Len() != 0 || serve(t, index, "POST", "/mail").Code != 405 {
		t.Error("unexpected preview method handling")
	}
	for _, invalid := range []map[string]mailer.Message{{"": ticket(t)}, {"bad": {Body: "\xff"}}} {
		if h, err := preview.Index(invalid); h != nil || err == nil {
			t.Fatal("accepted invalid index")
		}
	}
}
