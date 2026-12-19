// Package preview displays trusted, application-generated mail in development.
// Mount each example behind a development-only route. Never pass incoming mail.
package preview

import (
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/mbriggs/grail/mailer"
	"golang.org/x/net/html"
)

// New prepares a read-only body preview without sending the message.
// HTML is preferred. Use ?part=text/plain or ?part=text/html to select
// a specific alternative. The handler omits headers and downloads.
func New(m mailer.Message) (http.Handler, error) {
	if !utf8.ValidString(m.Body) || !utf8.ValidString(string(m.HTML)) {
		return nil, errors.New("preview: invalid UTF-8")
	}
	images := make(map[string]string)
	for _, file := range m.Attachments {
		if file.ContentID == "" {
			continue
		}
		if _, err := file.URL(); err != nil {
			return nil, err
		}
		if m.HTML == "" {
			return nil, errors.New("preview: inline part requires HTML")
		}
		if _, ok := images[file.ContentID]; ok {
			return nil, errors.New("preview: duplicate content ID")
		}
		kind, _, err := mime.ParseMediaType(file.Type)
		if err != nil {
			return nil, err
		}
		images[file.ContentID] = ""
		switch kind {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
			images[file.ContentID] = "data:" + kind + ";base64," + base64.StdEncoding.EncodeToString(file.Data)
		}
	}
	var doc *html.Node
	if m.HTML != "" {
		var err error
		doc, err = html.Parse(strings.NewReader(string(m.HTML)))
		if err != nil {
			return nil, err
		}
		replaceImages(doc, images)
	}
	return body{doc, m.Body}, nil
}

func replaceImages(doc *html.Node, images map[string]string) {
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode || n.Namespace != "" || n.Data != "img" {
			continue
		}
		for i, a := range n.Attr {
			if a.Namespace != "" || a.Key != "src" {
				continue
			}
			scheme, id, ok := strings.Cut(a.Val, ":")
			if ok && strings.EqualFold(scheme, "cid") && images[id] != "" {
				n.Attr[i].Val = images[id]
			}
			break
		}
	}
}

type body struct {
	doc  *html.Node
	text string
}

func prepare(w http.ResponseWriter, r *http.Request) bool {
	h := w.Header()
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Add("Content-Security-Policy", "sandbox; default-src 'none'; img-src data:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return false
	}
	return true
}

func (b body) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !prepare(w, r) {
		return
	}
	h := w.Header()
	part := r.URL.Query().Get("part")
	switch {
	case b.doc != nil && (part == "" || part == "text/html"):
		h.Set("Content-Type", "text/html; charset=utf-8")
		if r.Method != http.MethodHead {
			_ = html.Render(w, b.doc)
		}
	case (b.text != "" || b.doc == nil) && (part == "" || part == "text/plain"):
		h.Set("Content-Type", "text/plain; charset=utf-8")
		if r.Method != http.MethodHead {
			_, _ = io.WriteString(w, b.text)
		}
	default:
		http.NotFound(w, r)
	}
}
