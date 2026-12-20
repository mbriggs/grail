package publichttp

import (
	"errors"
	"net/http"
	"net/url"
	"time"
)

// Options bounds requests to links supplied by users. Its zero value
// permits HTTP and HTTPS on ports 80 and 443, up to five redirects,
// seven seconds per request and five MiB per response body.
type Options struct {
	// Transport defaults to the pinned publichttp.Transport. Override
	// it only for tests or with another transport that independently
	// checks and pins public addresses on every request.
	Transport                http.RoundTripper
	Timeout                  time.Duration
	MaxBytes                 int64
	MaxRedirects             int  // negative disables redirects
	RequireAbsoluteRedirects bool // require an absolute Location on every hop
}

// NewClient is shorthand for Options{Timeout: timeout}.Client().
func NewClient(timeout time.Duration) *http.Client {
	return Options{Timeout: timeout}.Client()
}

// Client returns a reusable client. Nonpositive time and byte limits select
// the defaults. Read the response to EOF to detect an oversized stream.
// An excessive Content-Length or a stream over the limit returns an
// *http.MaxBytesError. The caller closes the response body.
func (o Options) Client() *http.Client {
	if o.Timeout <= 0 {
		o.Timeout = Transport{}.timeout()
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = 5 << 20
	}
	if o.MaxRedirects == 0 {
		o.MaxRedirects = 5
	}
	if o.Transport == nil {
		o.Transport = Transport{Timeout: o.Timeout}
	}
	return &http.Client{Transport: boundedTransport{o.Transport, o.MaxBytes}, Timeout: o.Timeout, CheckRedirect: o.redirect}
}

func (o Options) redirect(next *http.Request, via []*http.Request) error {
	// The client constructs a fresh body before calling CheckRedirect.
	if next.Body != nil && next.Body != http.NoBody {
		return errors.Join(errors.New("publichttp: cannot replay a body on redirect"), next.Body.Close())
	}
	if len(via) > o.MaxRedirects {
		return errors.New("publichttp: too many redirects")
	}
	previous := via[len(via)-1]
	if previous.URL.Scheme == "https" && next.URL.Scheme != "https" {
		return errDestination
	}
	if o.RequireAbsoluteRedirects {
		target, err := url.Parse(next.Response.Header.Get("Location"))
		if err != nil || !target.IsAbs() {
			return errDestination
		}
	}
	// net/http carries original headers and generates a Referer. Even a
	// same-host redirect can lead to an unrelated user-controlled page.
	clear(next.Header)
	return nil
}

type boundedTransport struct {
	base  http.RoundTripper
	limit int64
}

func (t boundedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if !validRequest(r) || !webPort(r.URL) {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return nil, errDestination
	}
	response, err := t.base.RoundTrip(r)
	if err != nil || response == nil || response.Body == nil {
		return response, err
	}
	if r.Method != http.MethodHead && response.ContentLength > t.limit {
		return nil, errors.Join(&http.MaxBytesError{Limit: t.limit}, response.Body.Close())
	}
	response.Body = http.MaxBytesReader(nil, response.Body, t.limit)
	return response, nil
}

func webPort(u *url.URL) bool {
	switch u.Port() {
	case "", "80", "443":
		return true
	}
	return false
}
