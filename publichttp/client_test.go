package publichttp

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

type clientBody struct {
	io.Reader
	closed bool
}

func (b *clientBody) Close() error { b.closed = true; return nil }

type failedClose struct {
	io.Reader
	calls int
}

func (b *failedClose) Close() error {
	b.calls++
	return io.ErrClosedPipe
}

func TestRejectedBodyClose(t *testing.T) {
	for _, tc := range []struct {
		transport http.RoundTripper
		url       string
	}{
		{Transport{}, "ftp://docs.example/"},
		{Transport{}, "http://127.0.0.1/"},
		{boundedTransport{}, "https://docs.example:81/"},
	} {
		body := &failedClose{Reader: strings.NewReader("draft")}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, tc.url, body)
		if err != nil {
			t.Fatal(err)
		}
		res, err := tc.transport.RoundTrip(req)
		if res != nil {
			if closeErr := res.Body.Close(); closeErr != nil {
				t.Error(closeErr)
			}
			t.Fatal("accepted rejected destination", tc.url)
		}
		if body.calls != 1 || !errors.Is(err, errDestination) || !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("%s closed %d times: %v", tc.url, body.calls, err)
		}
	}
}

func TestClientLimits(t *testing.T) {
	if client := NewClient(0); client.Timeout != 7*time.Second {
		t.Fatal(client.Timeout)
	}
	for _, tc := range []struct {
		method, body string
		length       int64
		large        bool
	}{
		{"GET", "abc", 3, false}, {"GET", "abc", -1, false}, {"GET", "abcd", 4, true},
		{"GET", "abcd", 1, true}, {"GET", "abcd", -1, true}, {"HEAD", "", 300, false},
	} {
		body := &clientBody{Reader: strings.NewReader(tc.body)}
		opts := Options{MaxBytes: 3, Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, ContentLength: tc.length, Body: body}, nil
		})}
		req, err := http.NewRequestWithContext(t.Context(), tc.method, "https://news.example:443/story", nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := opts.Client().Do(req)
		if err == nil {
			var data []byte
			data, err = io.ReadAll(res.Body)
			if closeErr := res.Body.Close(); closeErr != nil {
				t.Fatal(closeErr)
			}
			if len(data) > 3 || string(data) != tc.body[:min(len(tc.body), 3)] {
				t.Fatalf("%+v: data %q", tc, data)
			}
		}
		var tooLarge *http.MaxBytesError
		if !body.closed || (err != nil) != tc.large || (tc.large && (!errors.As(err, &tooLarge) || tooLarge.Limit != 3)) {
			t.Fatalf("%+v: closed %v error %v", tc, body.closed, err)
		}
	}
}

func TestClientRedirects(t *testing.T) {
	for _, tc := range []struct {
		target            string
		hops, limit       int
		absolute, allowed bool
	}{
		{"/relative", 5, 0, false, true}, {"/relative", 6, 0, false, false},
		{"/relative", 1, -1, false, false}, {"/relative", 1, 0, true, false},
		{"https://other.example/page", 1, 1, true, true},
		{"http://news.example:80/", 1, 0, false, false},
		{"https://other.example:8443/", 1, 0, false, false},
		{"https://user@news.example/", 1, 0, false, false},
		{"file:///invalid", 1, 0, false, false},
	} {
		calls := 0
		opts := Options{MaxRedirects: tc.limit, RequireAbsoluteRedirects: tc.absolute, Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			if calls > 0 && len(r.Header) != 0 {
				t.Fatalf("redirect forwarded headers: %v", r.Header)
			}
			calls++
			if calls <= tc.hops {
				return &http.Response{StatusCode: 302, Header: http.Header{"Location": {tc.target}}, Body: http.NoBody}, nil
			}
			return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
		})}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://news.example/secret", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer first")
		req.Header.Set("Cookie", "session=first")
		req.Header.Set("X-Token", "first")
		res, err := opts.Client().Do(req)
		if err == nil {
			if closeErr := res.Body.Close(); closeErr != nil {
				t.Fatal(closeErr)
			}
		}
		wantCalls := tc.hops
		if tc.allowed {
			wantCalls++
		}
		if (err == nil) != tc.allowed || calls != wantCalls {
			t.Errorf("%+v: %d calls, %v", tc, calls, err)
		}
	}
}

func TestClientDestinations(t *testing.T) {
	for _, raw := range []string{"https://news.example:8080/", "http://news.example:81/", "https://user@news.example", "ftp://news.example"} {
		client := Options{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			t.Fatal("request reached transport", r.URL)
			return nil, nil
		})}.Client()
		body := &clientBody{Reader: strings.NewReader("data")}
		req, err := http.NewRequestWithContext(t.Context(), "POST", raw, body)
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Do(req)
		if err == nil {
			if closeErr := res.Body.Close(); closeErr != nil {
				t.Fatal(closeErr)
			}
		}
		if !errors.Is(err, errDestination) || !body.closed {
			t.Errorf("accepted %s or left body open: %v", raw, err)
		}
	}
	calls := 0
	client := Options{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		testcases.Close(t, r.Body)
		return &http.Response{StatusCode: 307, Header: http.Header{"Location": {"https://other.example"}}, Body: http.NoBody}, nil
	})}.Client()
	replay := &clientBody{Reader: strings.NewReader("data")}
	req, err := http.NewRequestWithContext(t.Context(), "POST", "http://news.example:80", strings.NewReader("data"))
	if err != nil {
		t.Fatal(err)
	}
	req.GetBody = func() (io.ReadCloser, error) { return replay, nil }
	res, err := client.Do(req)
	if err == nil {
		if closeErr := res.Body.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
	}
	if err == nil || calls != 1 || !replay.closed {
		t.Fatalf("body replay: %v %d %v", err, calls, replay.closed)
	}
}
