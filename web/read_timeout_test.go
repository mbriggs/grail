package web

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

func TestStalledRequestBody(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	read := make(chan error, 1)
	server := &http.Server{
		ReadHeaderTimeout: time.Second, ReadTimeout: 350 * time.Millisecond,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, readErr := io.Copy(io.Discard, r.Body)
			read <- readErr
			w.WriteHeader(http.StatusRequestTimeout)
		}),
	}
	done := make(chan error, 1)
	go func() { done <- serve(ctx, server, listener, nil) }()
	defer func() {
		cancel()
		if serveErr := <-done; serveErr != nil {
			t.Error(serveErr)
		}
	}()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, conn)
	if err = conn.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	testcases.WriteString(t, conn, "POST / HTTP/1.1\r\nHost: example.org\r\nContent-Length: 7\r\n\r\nfirst")
	select {
	case err = <-read:
		timeout, ok := errors.AsType[net.Error](err)
		if !ok || !timeout.Timeout() {
			t.Fatalf("waiting for the rest of the body: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("body read ignored configured server timeout")
	}
}
