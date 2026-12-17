package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStreamDispatch(t *testing.T) {
	refused := errors.New("refused")
	for _, stop := range []string{"", "after", "around", "cancel"} {
		t.Run("stop="+stop, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			w := httptest.NewRecorder()
			w.Header().Set("Cache-Control", "no-store")
			var cleaned, streamed bool
			chain := []Filter[*Controller]{
				{Around: func(_ *Controller, _ context.Context, next func() error) error {
					defer func() { cleaned = true }()
					if err := next(); err != nil {
						return err
					}
					if stop == "around" {
						return refused
					}
					if stop == "cancel" {
						cancel()
					}
					return nil
				}},
				{After: func(c *Controller, _ context.Context) error {
					c.Header().Set("Cache-Control", "private")
					if stop == "after" {
						return refused
					}
					return nil
				}},
			}
			action := filtered(chain, func(c *Controller, _ context.Context) (Response, error) {
				c.Header().Set("Set-Cookie", "download=1")
				return Stream(func(dst http.ResponseWriter) {
					if !cleaned || dst != w || streamed {
						t.Fatal("incorrect stream lifetime or writer")
					}
					streamed = true
					dst.WriteHeader(http.StatusPartialContent)
					dst.(http.Flusher).Flush()
					_, _ = dst.Write([]byte("part"))
				}), nil
			})
			err := Dispatch(w, httptest.NewRequestWithContext(ctx, "GET", "/", nil), Controller{}, action)
			if stop == "" {
				if err != nil || !streamed || w.Code != 206 || !w.Flushed || w.Body.String() != "part" || w.Header().Get("Cache-Control") != "private" || w.Header().Get("Set-Cookie") == "" {
					t.Fatal(err, w)
				}
				return
			}
			want := refused
			if stop == "cancel" {
				want = context.Canceled
			}
			if !errors.Is(err, want) || streamed || w.Body.Len() != 0 || w.Header().Get("Set-Cookie") != "" || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal(err, w)
			}
		})
	}

	stream := Stream(func(http.ResponseWriter) { t.Fatal("invalid stream ran") })
	body := func(w http.ResponseWriter) error { _, err := w.Write([]byte("body")); return err }
	for _, responses := range [][]Response{{body, stream}, {stream, body}, {stream, stream}, {Stream(nil)}} {
		w := httptest.NewRecorder()
		err := Send(t.Context(), w, func(dst http.ResponseWriter) error {
			for _, respond := range responses {
				if err := respond(dst); err != nil {
					return err
				}
			}
			return nil
		})
		if err == nil || w.Body.Len() != 0 {
			t.Fatal(err, w)
		}
	}
}
