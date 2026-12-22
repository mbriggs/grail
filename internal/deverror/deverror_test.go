package deverror_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/deverror"
)

func TestDetail(t *testing.T) {
	t.Parallel()
	message := "line one\r\nSet-Cookie: x\x00 é\xff" + strings.Repeat("é", 10_000)
	for _, tc := range []struct {
		name, token, sent string
		active, wanted    bool
	}{
		{name: "off", sent: "secret"},
		{name: "matching", token: "secret", sent: "secret", active: true, wanted: true},
		{name: "wrong", token: "secret", sent: "guess", active: true},
		{name: "missing", token: "secret", active: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
			r.Header.Set(deverror.Token, tc.sent)
			deverror.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if deverror.Active(r.Context()) != tc.active || tc.active && r.Header.Get(deverror.Token) != "" {
					t.Error("wrong mode or visible token")
				}
				deverror.Attach(r.Context(), w, deverror.Detail{Title: "Failed", Message: message})
			}), tc.token).ServeHTTP(w, r)
			if raw := w.Header().Get(deverror.Header); strings.ContainsAny(raw, "\r\n\x00 ") || len(raw) > 32<<10 {
				t.Errorf("unsafe header of %d bytes", len(raw))
			}
			d, ok := deverror.Take(w.Header())
			if ok != tc.wanted || w.Header().Get(deverror.Header) != "" {
				t.Fatal(ok, w.Header())
			}
			if ok && (!strings.HasPrefix(d.Message, "line one\r\nSet-Cookie: x\x00 é\uFFFDé") || !strings.HasSuffix(d.Message, "é\n[truncated]")) {
				t.Errorf("%.60q", d.Message)
			}
		})
	}
	h := http.Header{deverror.Header: {"not base64!"}}
	if _, ok := deverror.Take(h); ok || len(h) != 0 {
		t.Error("kept a malformed cause")
	}
}

// Each way of starting a response makes a later cause unsafe to send.
func TestStarted(t *testing.T) {
	t.Parallel()
	for name, start := range map[string]func(http.ResponseWriter) error{
		"write":  func(w http.ResponseWriter) error { _, err := w.Write([]byte("x")); return err },
		"status": func(w http.ResponseWriter) error { w.WriteHeader(204); return nil },
		"flush":  func(w http.ResponseWriter) error { w.(http.Flusher).Flush(); return nil },
		"hijack": func(w http.ResponseWriter) error {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				return err
			}
			return conn.Close()
		},
		// Long transfers extend their deadline before sending anything.
		"deadline": func(w http.ResponseWriter) error {
			return http.NewResponseController(w).SetWriteDeadline(time.Now().Add(time.Minute))
		},
		"early hints": func(w http.ResponseWriter) error { w.WriteHeader(103); return nil },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(deverror.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !deverror.Wanted(r.Context()) {
					t.Error("refused a new response")
				}
				if err := start(w); err != nil {
					t.Error(err)
				}
				if deverror.Wanted(r.Context()) != (name == "early hints" || name == "deadline") {
					t.Error("wrong state after starting")
				}
			}), "token"))
			defer server.Close()
			r, err := http.NewRequestWithContext(t.Context(), "GET", server.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			r.Header.Set(deverror.Token, "token")
			if resp, err := server.Client().Do(r); err == nil {
				_ = resp.Body.Close()
			} else if name != "hijack" {
				t.Error(err)
			}
		})
	}
}
