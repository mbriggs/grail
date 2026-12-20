package mailbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

func TestRelayProtocols(t *testing.T) {
	t.Run("Postgres", func(t *testing.T) {
		checkRelayProtocols(t, func(t *testing.T) (http.Handler, receiptCounts) {
			db := database(t)
			return Relay{DB: db, Password: "test", MaxBytes: 512}, func(receipts, jobs *int) error {
				return db.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM grail_mailbox.inbound_emails),count(*) FROM grail_jobs.pending").Scan(receipts, jobs)
			}
		})
	})
	t.Run("SQLite", func(t *testing.T) {
		checkRelayProtocols(t, func(t *testing.T) (http.Handler, receiptCounts) {
			db := sqliteMailbox(t)
			return SQLiteRelay{DB: db, Password: "test", MaxBytes: 512}, func(receipts, jobs *int) error {
				return db.QueryRowContext(t.Context(), "SELECT (SELECT count(*) FROM grail_mailbox_inbound_emails),count(*) FROM grail_jobs_pending").Scan(receipts, jobs)
			}
		})
	})
}

type receiptCounts func(receipts, jobs *int) error

func checkRelayProtocols(t *testing.T, open func(*testing.T) (http.Handler, receiptCounts)) {
	t.Helper()
	for _, protocol := range []int{1, 2} {
		t.Run(fmt.Sprintf("HTTP%d", protocol), func(t *testing.T) {
			relay, counts := open(t)
			read, finished := make(chan struct{}), make(chan struct{})
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/partial" {
					relay.ServeHTTP(w, r)
					return
				}
				defer close(finished)
				r.Body = &observedRelayBody{r.Body, read}
				response := &relayStatus{ResponseWriter: w}
				relay.ServeHTTP(response, r)
				if response.code != http.StatusBadRequest {
					t.Errorf("partial relay returned %d, want 400", response.code)
				}
			}))
			server.EnableHTTP2 = protocol == 2
			server.StartTLS()
			defer server.Close()
			defer server.CloseClientConnections()
			server.Client().Timeout = 10 * time.Second
			check := func(n int) {
				t.Helper()
				var receipts, jobs int
				if err := counts(&receipts, &jobs); err != nil || receipts != n || jobs != n {
					t.Fatalf("receipts=%d jobs=%d after HTTP/%d, want %d of each: %v", receipts, jobs, protocol, n, err)
				}
			}
			stopRelayUpload(t, server, read, finished)
			check(0)
			sendRelayRequest(t, server, protocol, http.MethodHead, http.StatusMethodNotAllowed)
			check(0)
			for range 2 {
				sendRelayRequest(t, server, protocol, http.MethodPost, http.StatusNoContent)
				check(1)
			}
		})
	}
}

func relayRequest(t *testing.T, ctx context.Context, method, url string, body io.Reader) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("actionmailbox", "test")
	req.Header.Set("Content-Type", "message/rfc822")
	return req
}

func sendRelayRequest(t *testing.T, server *httptest.Server, proto int, method string, status int) {
	t.Helper()
	var reused atomic.Bool
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { reused.Store(info.Reused) }})
	var source io.Reader
	if method == http.MethodPost {
		source = strings.NewReader("To: a@example.org\r\n\r\npartial message")
	}
	resp, err := server.Client().Do(relayRequest(t, ctx, method, server.URL, source))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	err = errors.Join(err, resp.Body.Close())
	if err != nil || len(body) != 0 || resp.TLS == nil || resp.ProtoMajor != proto || resp.StatusCode != status {
		t.Fatalf("%s: %s %s body=%q: %v", method, resp.Proto, resp.Status, body, err)
	}
	if method == http.MethodHead && resp.Header.Get("Allow") != "POST" {
		t.Fatal("missing POST method on HEAD response")
	}
	if method == http.MethodPost && !reused.Load() {
		t.Fatalf("HTTP/%d relay did not reuse the TLS connection", proto)
	}
}

// The canceled client cannot inspect the status written by the handler.
type relayStatus struct {
	http.ResponseWriter
	code int
}

func (r *relayStatus) WriteHeader(status int) {
	r.code = status
	r.ResponseWriter.WriteHeader(status)
}

type observedRelayBody struct {
	io.ReadCloser
	read chan struct{}
}

func (b *observedRelayBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 && b.read != nil {
		close(b.read)
		b.read = nil
	}
	return n, err
}

// Do not end the request cleanly. Cancel while the relay is still reading
// the message so the server must abandon the incomplete receipt.
func stopRelayUpload(t *testing.T, server *httptest.Server, read, finished <-chan struct{}) {
	t.Helper()
	limit, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	ctx, cancel := context.WithCancel(limit)
	defer cancel()
	r, w := io.Pipe()
	defer testcases.Close(t, r)
	defer testcases.Close(t, w)
	prefix := strings.NewReader("To: a@example.org\r\n\r\npartial")
	req := relayRequest(t, ctx, http.MethodPost, server.URL+"/partial", io.MultiReader(prefix, r))
	req.ContentLength = 256
	result := make(chan error, 1)
	go func() {
		resp, err := server.Client().Do(req)
		if resp != nil {
			err = errors.Join(err, resp.Body.Close())
		}
		result <- err
	}()
	select {
	case <-read:
		cancel()
		if err := w.CloseWithError(context.Canceled); err != nil {
			t.Fatal(err)
		}
	case err := <-result:
		t.Fatalf("upload ended before cancellation: %v", err)
	case <-limit.Done():
		t.Fatal("relay did not read partial message")
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("upload cancellation: %v", err)
		}
	case <-limit.Done():
		t.Fatal("client did not stop sending")
	}
	select {
	case <-finished:
	case <-limit.Done():
		t.Fatal("relay did not stop reading")
	}
}
