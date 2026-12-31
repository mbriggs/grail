package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

type headWriter struct{ *httptest.ResponseRecorder }

func (w headWriter) Write([]byte) (int, error) { return 0, http.ErrBodyNotAllowed }

func TestHeadBufferDoesNotDeliverBody(t *testing.T) {
	for _, head := range []bool{false, true} {
		w := headWriter{httptest.NewRecorder()}
		out := newBuffer(w)
		out.head = head
		err := out.send(context.Background(), w, func(w http.ResponseWriter) error { _, err := w.Write([]byte("rendered")); return err })
		if head && err != nil {
			t.Fatal(err)
		}
		if !head && !errors.Is(err, http.ErrBodyNotAllowed) {
			t.Fatalf("GET delivery error: %v", err)
		}
	}
}

func TestFailureDoesNotOverwriteUnknownDeepDelivery(t *testing.T) {
	var err error = &deliveryError{errors.New("disconnected")}
	for range 70 {
		err = errors.Join(err)
	}
	w := httptest.NewRecorder()
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.WriteString("committed")
	Failure(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil), err)
	if w.Body.String() != "committed" {
		t.Fatalf("replaced committed body: %q", w.Body.String())
	}
}

func TestHostAuthorizationRejectsUnlistedHost(t *testing.T) {
	h := hostAuthorization("example.com")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for _, tc := range []struct {
		host   string
		status int
	}{{"example.com:443", 204}, {"EXAMPLE.COM", 204}, {"attacker.example", 403}, {"example.com.attacker", 403}} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		r.Host = tc.host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%s: %d", tc.host, w.Code)
		}
	}
}

// An error with too many causes to look through still gets an answer.
func TestActionFailsWithManyCauses(t *testing.T) {
	failures := make([]error, 100)
	for i := range failures {
		failures[i] = fmt.Errorf("row %d", i)
	}
	h := handler(Controller{}, func(*Controller, context.Context) (Response, error) { return nil, errors.Join(failures...) })
	w := httptest.NewRecorder()
	h(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
	if w.Code != http.StatusInternalServerError || w.Body.String() != "Could not complete the request. Please try again.\n" {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
}
