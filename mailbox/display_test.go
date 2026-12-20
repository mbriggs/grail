package mailbox

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"image"
	"image/png"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/storage"
	"golang.org/x/net/html"
)

// The desk shows prose and inline pictures. Rebuild the fragment so even
// same-origin URLs, styles and source sets supplied by a sender disappear.
func ticketHTML(body []byte, ticket int64, ids []string) (string, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	var out strings.Builder
	out.WriteString("<!doctype html><meta charset=utf-8><main>")
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		if n.Type == html.TextNode {
			out.WriteString(html.EscapeString(n.Data))
			return
		}
		if n.Namespace != "" {
			return
		}
		switch n.Data {
		case "html", "body", "div", "p", "b", "strong", "span", "i", "em", "a":
			for child := n.FirstChild; child != nil; child = child.NextSibling {
				visit(child)
			}
			if n.Data == "p" || n.Data == "div" {
				out.WriteString("<br>")
			}
		case "br":
			out.WriteString("<br>")
		case "img":
			for _, a := range n.Attr {
				if a.Key == "src" && a.Namespace == "" && strings.HasPrefix(a.Val, "cid:") {
					id := strings.TrimPrefix(a.Val, "cid:")
					if slices.Contains(ids, id) {
						fmt.Fprintf(&out, `<img src="/tickets/%d/images/%s" alt="">`, ticket, html.EscapeString(id))
					}
					break
				}
			}
		}
	}
	for n := doc.FirstChild; n != nil; n = n.NextSibling {
		if n.Type == html.ElementNode {
			visit(n)
		}
	}
	out.WriteString("</main>")
	return out.String(), nil
}

// The authenticated agent is fixed by the test server. Each resource
// checks current assignment independently, including after a page load.
func ticketDesk(t *testing.T, db record.DB, agent int64) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		ticket, err := strconv.ParseInt(r.PathValue("ticket"), 10, 64)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if id := r.PathValue("id"); id != "" {
			data, ticketImageErr := ticketImage(r.Context(), db, agent, ticket, "cid:"+id)
			if ticketImageErr != nil {
				ticketFailure(w, r, ticketImageErr)
				return
			}
			preview := storage.Thumbnail(data, 640, 480)
			if preview == nil {
				http.NotFound(w, r)
				return
			}
			storage.ServePNG(w, r, bytes.NewReader(preview))
			return
		}
		var body []byte
		var ids []string
		err = db.QueryRow(r.Context(), `SELECT data, ARRAY(SELECT cid FROM ticket_parts
 WHERE ticket=t.id AND cid<>'' AND kind='image/png')
 FROM tickets t JOIN ticket_parts p ON p.ticket=t.id
 WHERE t.agent=$1 AND t.id=$2 AND p.kind='text/html' AND filename=''
 ORDER BY position LIMIT 1`, agent, ticket).Scan(&body, &ids)
		if err != nil {
			ticketFailure(w, r, err)
			return
		}
		page, err := ticketHTML(body, ticket, ids)
		if err != nil {
			ticketFailure(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; base-uri 'none'; form-action 'none'")
		testcases.WriteString(t, w, page)
	}
}

func ticketFailure(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	http.Error(w, "ticket unavailable", 500)
}

func deskMessage(t *testing.T, width int) []byte {
	t.Helper()
	var photo bytes.Buffer
	if err := png.Encode(&photo, image.NewRGBA(image.Rect(0, 0, width, 1))); err != nil {
		t.Fatal(err)
	}
	msg := receiptMessage("Delivery", nil)
	msg.To[0].Address = "tickets@example.org"
	const markup = `<base href="https://tracker.invalid/"><style>@import "/track";</style><p>Tea &amp; 茶 &lt;img src=/track&gt;</p><a href="/track"><img src="cid:photo@shop.test" srcset="/track 1x" onload="fetch('/track')"></a><img src="https://tracker.invalid/pixel"><img src="/track"><img src="cid:absent@shop.test"><img src="cid:download@shop.test"><svg><image href="/track"/></svg><script>fetch('/track')</script>`
	msg.HTML = markup
	msg.Attachments = []mailer.Attachment{
		{Name: "photo.png", Type: "image/png", ContentID: "photo@shop.test", Data: photo.Bytes()},
		{Name: "download.bin", Type: "application/octet-stream", ContentID: "download@shop.test", Data: photo.Bytes()},
		{Name: "bad.png", Type: "image/png", ContentID: "bad@shop.test", Data: []byte("<svg/>")},
	}
	// The second ticket has a Shift_JIS HTML alternative alongside
	// a UTF-8 text body. Keep a short placeholder clear of soft line breaks.
	if width == 2 {
		// #nosec G203 -- Only the fixed MIME fixture changes encoding. The renderer must still strip its active tags.
		msg.HTML = template.HTML(strings.Replace(markup, "茶", "X", 1))
	}
	raw, err := msg.Encode(time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if width == 2 {
		raw = bytes.Replace(raw, []byte("text/html; charset=utf-8"), []byte("text/html; charset=Shift_JIS"), 1)
		raw = bytes.Replace(raw, []byte("&amp; X"), []byte("&amp; =92=83"), 1)
	}
	return raw
}
