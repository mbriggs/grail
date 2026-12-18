package opengraph

import (
	"context"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/mbriggs/grail/publichttp"
)

var media = regexp.MustCompile(`(?i)\.(zip|tar|gz|bz2|rar|7z|dmg|exe|msi|pkg|deb|iso|jpg|jpeg|png|gif|bmp|mp4|mov|avi|mkv|wmv|flv|heic|heif|mp3|wav|ogg|aac|wma|webm|ogv|mpg|mpeg)\b`)

type transport interface {
	http.RoundTripper
	Resolve(context.Context, string) (netip.Addr, error)
}

// Fetch gives DNS, redirects, the document and the image one shared budget.
// An unavailable preview must never prevent sending a message.
func Fetch(ctx context.Context, raw string) *Preview {
	return fetch(ctx, raw, publichttp.Transport{})
}

func fetch(ctx context.Context, raw string, tr transport) *Preview {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	u := location(raw)
	if u == nil || media.MatchString(raw) {
		return nil
	}
	if u.Path != "" && u.Path != "/" {
		switch strings.ToLower(u.Hostname()) {
		case "twitter.com", "www.twitter.com", "x.com", "www.x.com":
			u.Host = "fxtwitter.com"
		}
	}
	p := page(ctx, tr, u.String())
	if p.Title == "" || p.Description == "" {
		return nil
	}
	if !canonical(ctx, tr, p.URL) {
		p.URL = raw
	}
	if !image(ctx, tr, p.Image) {
		p.Image = ""
	}
	if ctx.Err() != nil {
		return nil
	}
	return &p
}

func location(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	return u
}

func canonical(ctx context.Context, tr transport, raw string) bool {
	u := location(raw)
	if u == nil {
		return false
	}
	_, err := tr.Resolve(ctx, u.Hostname())
	return err == nil
}

func request(ctx context.Context, tr transport, method, raw string) *http.Response {
	for range 10 {
		req, err := http.NewRequestWithContext(ctx, method, raw, nil)
		if err != nil || ctx.Err() != nil {
			return nil
		}
		res, err := tr.RoundTrip(req)
		if err != nil {
			return nil
		}
		if res.StatusCode/100 != 3 {
			return res
		}
		res.Body.Close()
		raw = res.Header.Get("Location")
		if location(raw) == nil {
			return nil
		}
	}
	return nil
}

const maxBody = 5 << 20

func page(ctx context.Context, tr transport, raw string) Preview {
	res := request(ctx, tr, "GET", raw)
	if res == nil {
		return Preview{}
	}
	defer res.Body.Close()
	kind, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != 200 || kind != "text/html" || res.ContentLength > maxBody {
		return Preview{}
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil || len(data) > maxBody {
		return Preview{}
	}
	return document(data)
}

func image(ctx context.Context, tr transport, raw string) bool {
	if location(raw) == nil {
		return false
	}
	res := request(ctx, tr, "HEAD", raw)
	if res == nil {
		return false
	}
	defer res.Body.Close()
	switch strings.ToLower(res.Header.Get("Content-Type")) {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return res.StatusCode/100 == 2
	}
	return false
}
