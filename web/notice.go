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
	// Alert is missing from a cookie written before alerts existed.
	Alert bool `json:"alert,omitzero"`
}

// RedirectWithNotice redirects like Redirect and gives the destination a short
// message, such as "Product saved." The controller that handles that page finds it
// in Notice, once. Another tab loading a different page leaves it alone.
//
// The visitor can read and change this cookie. Use FlashStore for a private or typed
// value.
func (c *Controller) RedirectWithNotice(target, text string) Response {
	return c.redirectWith(target, notice{Text: text})
}

// RedirectWithAlert is RedirectWithNotice for something that went wrong, such as
// "That link has expired." The controller finds it in Alert instead of Notice.
func (c *Controller) RedirectWithAlert(target, text string) Response {
	return c.redirectWith(target, notice{Text: text, Alert: true})
}

func (c *Controller) redirectWith(target string, message notice) Response {
	redirect := c.Redirect(target)
	return func(w http.ResponseWriter) error {
		if c.Request == nil {
			return errors.New("web: a notice needs a request")
		}
		if text := message.Text; text == "" || len(text) > noticeBytes || !utf8.ValidString(text) {
			return errors.New("web: a notice needs between 1 and 1000 bytes of text")
		}
		path, _, _ := strings.Cut(target, "#")
		message.Path, _, _ = strings.Cut(path, "?")
		data, err := json.Marshal(message)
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
	c.Notice, c.Alert = "", ""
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
	if message.Alert {
		c.Alert = message.Text
	} else {
		c.Notice = message.Text
	}
	expired := hostCookie(r, noticeCookie) //nolint:gosec // hostCookie sets every attribute.
	expired.MaxAge = -1
	c.out.notice = expired.String()
}

// settleNotice keeps a response to a request with a notice out of every cache, since
// any part of it may hold text the visitor chose. It removes the cookie with a page
// that could show the message. A redirect, an error, a stream or a change to part
// of the page leaves it for later.
func (b *buffer) settleNotice() {
	if b.notice == "" {
		return
	}
	for _, name := range []string{"ETag", "Last-Modified", "Expires", "CDN-Cache-Control", "Cloudflare-CDN-Cache-Control", "Surrogate-Control"} {
		b.frozen.Del(name)
	}
	b.frozen.Set("Cache-Control", "private, no-store")
	if b.stream == nil && b.status < 300 && !strings.HasPrefix(b.frozen.Get("Content-Type"), TurboStream) {
		b.frozen.Add("Set-Cookie", b.notice)
	}
}

// always writes a page in full, where a 304 would hide its notice.
func always(mediaType string, render func(io.Writer) error) Response {
	return func(w http.ResponseWriter) error {
		w.Header().Set("Content-Type", mediaType)
		return render(w)
	}
}
