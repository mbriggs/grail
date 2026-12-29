package web

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

// slowConn is a request's body and its connection's deadlines, on a test's own clock.
type slowConn struct {
	*httptest.ResponseRecorder
	body     io.Reader
	pause    func(sent int) time.Duration
	deadline time.Time
	answer   time.Time
	sent     int
}

func (c *slowConn) SetReadDeadline(at time.Time) error  { c.deadline = at; return nil }
func (c *slowConn) SetWriteDeadline(at time.Time) error { c.answer = at; return nil }
func (c *slowConn) Close() error                        { return nil }

func (c *slowConn) Read(p []byte) (int, error) {
	wait := c.pause(c.sent)
	if left := time.Until(c.deadline); !c.deadline.IsZero() && left < wait {
		time.Sleep(left)
		return 0, os.ErrDeadlineExceeded
	}
	time.Sleep(wait)
	n, err := c.body.Read(p[:min(len(p), 64)])
	c.sent += n
	return n, err
}

// upload is a form with a valid token in the header, from an address.
func (c *slowConn) upload(t *testing.T, address string) *http.Request {
	t.Helper()
	var form bytes.Buffer
	parts := multipart.NewWriter(&form)
	file, err := parts.CreateFormFile("photo", "a.png")
	if err == nil {
		_, err = file.Write(make([]byte, 1000))
	}
	if err = errors.Join(err, parts.Close()); err != nil {
		t.Fatal(err)
	}
	c.ResponseRecorder, c.body = httptest.NewRecorder(), &form
	r := httptest.NewRequestWithContext(t.Context(), "POST", "/", c)
	r.RemoteAddr, r.ContentLength = address, int64(form.Len())
	r.Header.Set("Content-Type", parts.FormDataContentType())
	return r
}

// withToken adds what a page of the handler gave to the browser.
func withToken(t *testing.T, h http.Handler, r *http.Request) *http.Request {
	t.Helper()
	page := httptest.NewRecorder()
	h.ServeHTTP(page, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
	r.AddCookie(page.Result().Cookies()[0])
	r.Header.Set("X-CSRF-Token", page.Body.String())
	return r
}

func tokenPage(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			testcases.WriteString(t, w, Token(r))
		}
	}
}

func TestFormUploadPatience(t *testing.T) {
	steady := func(int) time.Duration { return 29 * time.Second }
	silent := func(sent int) time.Duration {
		if sent > 500 {
			return time.Hour
		}
		return time.Second
	}
	for name, tc := range map[string]struct {
		pause func(int) time.Duration
		limit time.Duration
		want  int
		least time.Duration
		most  time.Duration
	}{
		"slow but steady":      {steady, 30 * time.Minute, 200, 5 * time.Minute, 30 * time.Minute},
		"steady past its time": {steady, time.Minute, 400, time.Minute, time.Minute},
		"silent":               {silent, 30 * time.Minute, 400, 30 * time.Second, time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := FormProtection{MaxMultipartBytes: 1 << 20, UploadTime: tc.limit}.Handler(tokenPage(t))
				c := &slowConn{pause: tc.pause}
				r := withToken(t, h, c.upload(t, "192.0.2.1:9"))
				start := time.Now()
				h.ServeHTTP(c, r)
				if took := time.Since(start); c.Code != tc.want || took < tc.least || took > tc.most {
					t.Fatalf("status %d after %v", c.Code, took)
				}
				// The answer gets the server's usual time from when the upload ended.
				if left := time.Until(c.answer); left != serverTimeout {
					t.Fatalf("%v left to answer", left)
				}
			})
		})
	}
}

func TestFormUploadShare(t *testing.T) {
	for name, tc := range map[string]struct {
		forms FormProtection
		from  []string // Who holds a place, before the last asks for one.
		want  int
	}{
		"half for one":             {FormProtection{MaxUploads: 4}, []string{"192.0.2.1:1", "192.0.2.1:2", "192.0.2.1:3"}, 503},
		"room for another":         {FormProtection{MaxUploads: 4}, []string{"192.0.2.1:1", "192.0.2.1:2", "192.0.2.2:1"}, 200},
		"one IPv6 network":         {FormProtection{MaxUploads: 4}, []string{"[2001:db8::1]:1", "[2001:db8::2]:1", "[2001:db8::3]:1"}, 503},
		"half is rounded up":       {FormProtection{MaxUploads: 3}, []string{"192.0.2.1:1", "192.0.2.1:2"}, 200},
		"an office":                {FormProtection{MaxUploads: 4, MaxUploadsPerIP: 4}, []string{"192.0.2.1:1", "192.0.2.1:2", "192.0.2.1:3", "192.0.2.1:4"}, 200},
		"all places are taken":     {FormProtection{MaxUploads: 2}, []string{"192.0.2.1:1", "192.0.2.2:1", "192.0.2.3:1"}, 503},
		"a socket has no visitors": {FormProtection{MaxUploads: 4}, []string{"@", "@", "@", "@"}, 200},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := tc.forms.Handler(tokenPage(t))
				held := func(int) time.Duration { return time.Minute }
				last := len(tc.from) - 1
				for _, address := range tc.from[:last] {
					c := &slowConn{pause: held}
					r := withToken(t, h, c.upload(t, address))
					go h.ServeHTTP(c, r)
				}
				synctest.Wait()
				c := &slowConn{pause: func(int) time.Duration { return 0 }}
				h.ServeHTTP(c, withToken(t, h, c.upload(t, tc.from[last])))
				if c.Code != tc.want {
					t.Fatalf("status %d, want %d", c.Code, tc.want)
				}
				// Every place is free again once the others are done.
				time.Sleep(time.Hour)
				for range tc.forms.MaxUploads {
					again := &slowConn{pause: func(int) time.Duration { return 0 }}
					if h.ServeHTTP(again, withToken(t, h, again.upload(t, tc.from[last]))); again.Code != 200 {
						t.Fatalf("a place was lost: %d", again.Code)
					}
				}
			})
		})
	}
}

// Changing address inside one's own IPv6 network doesn't start a new count.
func TestRemoteNetwork(t *testing.T) {
	for address, want := range map[string]string{"192.0.2.1:9": "192.0.2.1", "[2001:db8::1]:9": "2001:db8::/64", "@": ""} {
		if got := RemoteNetwork(&http.Request{RemoteAddr: address}); got != want {
			t.Errorf("%q: %q", address, got)
		}
	}
	if (FormProtection{MaxUploadsPerIP: -1}).Check() == nil {
		t.Error("accepted a negative share")
	}
}
