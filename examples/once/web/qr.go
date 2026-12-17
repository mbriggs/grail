package web

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	qrcode "github.com/skip2/go-qrcode"
)

func (ApplicationHelper) QRPath(link string) string {
	return "/qr_code/" + base64.URLEncoding.EncodeToString([]byte(link))
}

type sharedLink struct {
	ID, URL, Label, Title, Text string
	Private, Regenerate         bool
}

func (c *Account) Invitation(code string, admin bool) sharedLink {
	return sharedLink{
		ID: "invite_url", Regenerate: admin, URL: c.AbsoluteURL("/join/" + code), Label: "join link",
		Title: "Link to join Campfire", Text: "Hit this link to join me in Campfire and start chatting.",
	}
}

func (ApplicationHelper) SignInLink(url string) sharedLink {
	return sharedLink{
		ID: "session_transfer_url", Private: true, URL: url, Label: "auto-login link",
		Title: "Your sign-in link", Text: "This private link signs you in to Campfire. Do not share it with anyone else.",
	}
}

func qrCode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if len(id) > 4096 {
		w.WriteHeader(400)
		return
	}
	raw, err := base64.URLEncoding.Strict().DecodeString(id)
	if err != nil || !utf8.Valid(raw) || len(raw) == 0 {
		w.WriteHeader(400)
		return
	}
	link := string(raw)
	code, err := qrcode.New(link, qrcode.Highest)
	if err != nil {
		w.WriteHeader(400)
		return
	}
	data := qrSVG(code.Bitmap())
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	// A picture of an invitation or session transfer is itself a credential.
	if strings.Contains(link, "/session/") || strings.Contains(link, "/join/") {
		w.Header().Set("Cache-Control", "private, no-store")
	} else {
		// Active Support converts 1.year to the mean Gregorian year.
		w.Header().Set("Cache-Control", "public, max-age=31556952")
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// Only numeric coordinates enter the SVG. Draw adjacent modules as a run.
func qrSVG(bitmap [][]bool) []byte {
	n := len(bitmap)
	data := fmt.Appendf(nil, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges"><rect width="100%%" height="100%%" fill="white"/><path d="`, n, n)
	for y, row := range bitmap {
		for x := 0; x < len(row); {
			if !row[x] {
				x++
				continue
			}
			start := x
			for x < len(row) && row[x] {
				x++
			}
			data = fmt.Appendf(data, "M%d %dh%dv1H%dz", start, y, x-start, start)
		}
	}
	return append(data, `"/></svg>`...)
}
