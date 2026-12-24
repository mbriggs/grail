package web

import (
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const noticeCookie = "grail_notice"

// noticeLife covers the redirect. A longer one could show a stale message.
const noticeLife = time.Minute

// noticeBytes leaves room for the path in a 4 KB cookie after encoding.
const noticeBytes = 1000

type notice struct {
	Path string `json:"path"`
	Text string `json:"text"`
}

// RedirectWithNotice redirects like Redirect and gives the destination a short
// message, such as "Product saved." The controller that handles that page finds it
// in Notice, once. Another tab loading a different page leaves it alone.
//
// The visitor can read and change this cookie. Use FlashStore for a private or typed
// value.
func (c *Controller) RedirectWithNotice(target, text string) Response {
	redirect := c.Redirect(target)
	return func(w http.ResponseWriter) error {
		if c.Request == nil {
			return errors.New("web: a notice needs a request")
		}
		if text == "" || len(text) > noticeBytes || !utf8.ValidString(text) {
			return errors.New("web: a notice needs between 1 and 1000 bytes of text")
		}
		path, _, _ := strings.Cut(target, "#")
		path, _, _ = strings.Cut(path, "?")
		data, err := json.Marshal(notice{Path: path, Text: text})
		if err != nil {
			return err
		}
		cookie := hostCookie(c.Request, noticeCookie) //nolint:gosec // hostCookie sets every attribute.
		cookie.Value, cookie.MaxAge = base64.RawURLEncoding.EncodeToString(data), int(noticeLife.Seconds())
		if err := writeCookie(w, cookie); err != nil {
			return err
		}
		return redirect(w)
	}
}

// takeNotice reads a message meant for this page. The buffer removes the cookie once
// a page is on its way, so a redirect or a failure leaves the message for later.
func (c *Controller) takeNotice() {
	c.Notice = ""
	r := c.Request
	if r.Method != http.MethodGet || c.out == nil {
		return
	}
	cookie, err := r.Cookie(hostCookieName(r, noticeCookie))
	if err != nil {
		return
	}
	data, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		return
	}
	var message notice
	if json.Unmarshal(data, &message) != nil || message.Path != r.URL.EscapedPath() || len(message.Text) > noticeBytes {
		return
	}
	c.Notice = message.Text
	expired := hostCookie(r, noticeCookie) //nolint:gosec // hostCookie sets every attribute.
	expired.MaxAge = -1
	c.out.notice = expired.String()
}

// spendNotice removes the cookie with the page that could show it. That page may hold
// text the visitor chose, so a shared cache must not keep it.
func (b *buffer) spendNotice() {
	if b.notice == "" || b.status >= 300 {
		return
	}
	if b.public {
		b.frozen.Set("Cache-Control", "private, no-store")
		b.frozen.Del("ETag")
		b.frozen.Del("Last-Modified")
	}
	b.frozen.Add("Set-Cookie", b.notice)
}

// onceOnly keeps a page with a notice out of the browser's cache.
func onceOnly(mediaType string, render func(io.Writer) error) Response {
	return func(w http.ResponseWriter) error {
		w.Header().Set("Content-Type", mediaType)
		w.Header().Set("Cache-Control", "no-store")
		return render(w)
	}
}
