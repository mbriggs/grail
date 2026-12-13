package web

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestShutdownDrainsActiveRequest(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	draining := make(chan struct{})
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		select {
		case <-draining:
			io.WriteString(w, "finished")
		case <-r.Context().Done():
		}
	})}
	srv.RegisterOnShutdown(func() { close(draining) })
	done := make(chan error, 1)
	socketErr := errors.New("socket drain failed")
	go func() {
		done <- serve(ctx, srv, ln, func(ctx context.Context) error {
			select {
			case <-draining:
				return socketErr
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if b, err := io.ReadAll(resp.Body); err != nil || string(b) != "finished" {
		t.Fatalf("response %q: %v", b, err)
	}
	if err := <-done; !errors.Is(err, socketErr) {
		t.Fatal(err)
	}
	if srv.ReadHeaderTimeout != 5*time.Second || srv.IdleTimeout != time.Minute {
		t.Fatal(srv.ReadHeaderTimeout, srv.IdleTimeout)
	}
}

func TestHealth(t *testing.T) {
	for accept, want := range map[string]string{"": "text/html", "application/json": "application/json", "application/jsonp": "text/html", "application/json;q=0": "text/html"} {
		req := httptest.NewRequest("GET", "/up", nil)
		req.Header.Set("Accept", accept)
		w := httptest.NewRecorder()
		Health(w, req)
		if !strings.HasPrefix(w.Header().Get("Content-Type"), want) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(accept, w.Header())
		}
	}
}
