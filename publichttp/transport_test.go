package publichttp

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPinnedRedirect(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://proxy.invalid")
	var lookups, dials atomic.Int32
	tr := Transport{LookupNetIP: func(_ context.Context, network, host string) ([]netip.Addr, error) {
		if network != "ip" || host != "news.example" {
			t.Errorf("unexpected lookup %s %s", network, host)
		}
		answers := []netip.Addr{netip.MustParseAddr("127.0.0.1")}
		if lookups.Add(1) == 1 {
			answers = append(answers, netip.MustParseAddr("8.8.8.8"))
		}
		return answers, nil
	}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "news.example:8080" || r.URL.Path != "/article" {
			t.Errorf("request %s %s", r.Host, r.URL)
		}
		http.Redirect(w, r, "http://news.example:8080/image", http.StatusFound)
	}))
	defer server.Close()
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		if dials.Add(1) != 1 || address != "8.8.8.8:8080" {
			return nil, errors.New("unexpected dial " + address)
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	client := http.Client{Timeout: 5 * time.Second, Transport: roundTrip(func(r *http.Request) (*http.Response, error) { return tr.roundTrip(r, dial) })}
	req, requestErr := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://news.example:8080/article", nil)
	if requestErr != nil {
		t.Fatal(requestErr)
	}
	res, err := client.Do(req)
	if res != nil {
		if closeErr := res.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}
	if !errors.Is(err, errDestination) || dials.Load() != 1 || lookups.Load() != 2 {
		t.Fatalf("got %v after %d lookups and %d dials", err, lookups.Load(), dials.Load())
	}
}

func TestHeaderLimit(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Long", strings.Repeat("x", 100<<10))
	}))
	defer server.Close()
	tr := Transport{LookupNetIP: func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}}
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://news.example/", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tr.roundTrip(r, func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	})
	if err == nil {
		t.Error("took 100 KB of headers", res.Body.Close())
	}
}

func TestDestinations(t *testing.T) {
	var tr Transport
	for _, host := range []string{"", "0.0.0.0", "100.64.0.1", "127.0.0.1", "169.254.169.254", "10.0.0.1", "192.168.0.1", "198.19.0.1", "224.0.0.1", "::1", "::ffff:127.0.0.1", "fc00::1", "2001:db8::1", "2002::1", "2606:4700::1%en0"} {
		if _, err := tr.Resolve(t.Context(), host); !errors.Is(err, errDestination) {
			t.Fatal(host, err)
		}
	}
	for _, host := range []string{"1.1.1.1", "2606:4700:4700::1111"} {
		if ip, err := tr.Resolve(t.Context(), host); err != nil || ip.String() != host {
			t.Fatal(host, ip, err)
		}
	}
	for _, raw := range []string{"ftp://1.1.1.1", "http://user@1.1.1.1", "http://127.0.0.1", "http:opaque"} {
		r, err := http.NewRequestWithContext(t.Context(), "GET", raw, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		res, err := tr.roundTrip(r, func(context.Context, string, string) (net.Conn, error) { return nil, io.ErrUnexpectedEOF })
		if res != nil {
			if closeErr := res.Body.Close(); closeErr != nil {
				t.Error(closeErr)
			}
		}
		if !errors.Is(err, errDestination) {
			t.Fatal(raw, err)
		}
	}
}

func TestStalledResponse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := Transport{Timeout: time.Second}
		r, err := http.NewRequestWithContext(t.Context(), "GET", "http://1.1.1.1", nil)
		if err != nil {
			t.Fatal(err)
		}
		a, b := net.Pipe()
		defer testcases.Close(t, b)
		go func() { _, _ = io.Copy(io.Discard, b) }()
		start := time.Now()
		res, err := tr.roundTrip(r, func(context.Context, string, string) (net.Conn, error) { return a, nil })
		if res != nil {
			if closeErr := res.Body.Close(); closeErr != nil {
				t.Error(closeErr)
			}
		}
		var timeout net.Error
		if !errors.As(err, &timeout) || !timeout.Timeout() || time.Since(start) != time.Second {
			t.Fatalf("got %v after %s", err, time.Since(start))
		}
	})
}

func BenchmarkResolve(b *testing.B) {
	for _, host := range []string{"8.8.8.8", "192.0.2.1"} {
		b.Run(host, func(b *testing.B) {
			tr := Transport{}
			ctx := b.Context()
			b.ReportAllocs()
			for b.Loop() {
				ip, err := tr.Resolve(ctx, host)
				if ip.IsValid() != (host == "8.8.8.8") || (err == nil) != ip.IsValid() {
					b.Fatal(ip, err)
				}
			}
		})
	}
}

func TestTricklingResponse(t *testing.T) {
	for name, prefix := range map[string]string{
		"headers": "HTTP/1.1 200 OK\r\nX-Padding: ",
		"body":    "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				r, err := http.NewRequestWithContext(ctx, "GET", "http://1.1.1.1", nil)
				if err != nil {
					t.Fatal(err)
				}
				a, b := net.Pipe()
				done := make(chan struct{})
				defer func() {
					testcases.Close(t, b)
					<-done
				}()
				go func() {
					defer close(done)
					defer testcases.Close(t, b)
					req, readRequestErr := http.ReadRequest(bufio.NewReader(b))
					if readRequestErr != nil {
						t.Error(readRequestErr)
						return
					}
					testcases.Close(t, req.Body)
					if _, writeErr := io.WriteString(b, prefix); writeErr != nil {
						return
					}
					for range 100 {
						time.Sleep(100 * time.Millisecond)
						if _, writeErr := io.WriteString(b, "x"); writeErr != nil {
							return
						}
					}
				}()
				start := time.Now()
				// Every byte arrives before the idle timeout. Only the request deadline can stop the read.
				tr := Transport{Timeout: 500 * time.Millisecond}
				res, err := tr.roundTrip(r, func(context.Context, string, string) (net.Conn, error) { return a, nil })
				if res != nil {
					defer func() {
						if closeErr := res.Body.Close(); closeErr != nil {
							t.Error(closeErr)
						}
					}()
					_, err = io.Copy(io.Discard, res.Body)
				}
				if (res != nil) != (name == "body") || !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != time.Second {
					t.Fatalf("response=%v error=%v elapsed=%s", res != nil, err, time.Since(start))
				}
			})
		})
	}
}

func TestClientRejectsLocalDestination(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	client := NewClient(time.Second)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if resp != nil {
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}
	if !errors.Is(err, errDestination) {
		t.Fatalf("expected local destination rejection, got %v", err)
	}
}
