package mailer

import (
	"bytes"
	"net/mail"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestInlineDelivery(t *testing.T) {
	files := fstest.MapFS{
		"notice.text.grail": {Data: []byte("Badges")},
		"notice.html.grail": {Data: []byte(`<img src="{{ data.One.URL() }}"><img src="{{ data.Two.URL() }}">`)},
	}
	type badges struct{ One, Two Attachment }
	views, err := LoadViews[struct{}, badges](files, "notice")
	if err != nil {
		t.Fatal(err)
	}
	a := Inline("same.png", "image/png", []byte{0, 1})
	b := Inline("same.png", "image/png", []byte{255, 2})
	if a.ContentID == b.ContentID {
		t.Fatal("same ID for two parts")
	}
	b.ContentID = "badge-2@store.example.org"
	download := Attachment{Name: "notes.txt", Type: "text/plain", Data: []byte("notes")}
	for _, mixed := range []bool{false, true} {
		m := example()
		m.Attachments = []Attachment{a, b}
		if mixed {
			m.Attachments = []Attachment{download, a, download, b}
		}
		msg, err := views.Render(struct{}{}, badges{a, b}, m)
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			wire, err := msg.Encode(time.Unix(0, 0))
			if err != nil {
				t.Fatal(err)
			}
			raw, err := mail.ReadMessage(bytes.NewReader(wire))
			if err != nil {
				t.Fatal(err)
			}
			root := readPart(t, raw.Header.Get("Content-Type"), "", raw.Body)
			if mixed {
				if root.kind != "multipart/mixed" || len(root.parts) != 3 {
					t.Fatal(root)
				}
				for _, file := range root.parts[1:] {
					if file.id != "" || file.disposition != "attachment" || file.filename != download.Name || !bytes.Equal(file.data, download.Data) {
						t.Fatal(file)
					}
				}
				root = root.parts[0]
			}
			if root.kind != "multipart/alternative" || len(root.parts) != 2 || string(root.parts[0].data) != "Badges" {
				t.Fatal(root)
			}
			root = root.parts[1]
			if root.kind != "multipart/related" || root.params["type"] != "text/html" || len(root.parts) != 3 || root.parts[0].kind != root.params["type"] {
				t.Fatal(root)
			}
			if string(root.parts[0].data) != `<img src="cid:`+a.ContentID+`"><img src="cid:`+b.ContentID+`">` {
				t.Fatal(root.parts[0])
			}
			for i, expected := range []Attachment{a, b} {
				got := root.parts[i+1]
				if got.id != "<"+expected.ContentID+">" || got.disposition != "inline" || got.filename != expected.Name || !bytes.Equal(got.data, expected.Data) {
					t.Fatal(got)
				}
			}
		}
	}
	a.ContentID = `bad" onerror="bad@x`
	if got, err := views.Render(struct{}{}, badges{a, b}, example()); err == nil || got.HTML != "" || got.Body != "" {
		t.Fatal(got, err)
	}
}

func TestInvalidInline(t *testing.T) {
	m := example()
	m.HTML = "<p>Badges</p>"
	for _, id := range []string{"no-domain", "a@", "<a@b>", "a@x\nBcc: x", "a..b@host", "x@y@z", "a@.b", "a%20b@x", "a/b@x", "茶@x", strings.Repeat("x", 980) + "@x"} {
		f := Attachment{ContentID: id, Name: "a", Type: "image/png"}
		if url, err := f.URL(); err == nil || url != "" {
			t.Fatal(id)
		}
		m.Attachments = []Attachment{f}
		if wire, err := m.Encode(time.Time{}); err == nil || wire != nil {
			t.Fatal(id)
		}
	}
	a := Inline("a", "image/png", nil)
	m.Attachments = []Attachment{a, a}
	if wire, err := m.Encode(time.Time{}); err == nil || wire != nil {
		t.Fatal("duplicate IDs")
	}
	m.Attachments = m.Attachments[:1]
	m.HTML = ""
	if wire, err := m.Encode(time.Time{}); err == nil || wire != nil {
		t.Fatal("missing HTML")
	}
	if _, err := (Attachment{}).URL(); err == nil {
		t.Fatal("download has URL")
	}
}
