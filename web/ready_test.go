package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/report"
)

func productionApp(app App) App {
	app.Env = func(key string) string {
		return map[string]string{"GRAIL_ENV": "production", "GRAIL_ALLOWED_HOSTS": "shop.example", "GRAIL_TRUSTED_PROXIES": "192.0.2.0/24"}[key]
	}
	return app
}

func readyHandler(t *testing.T, app App) http.Handler {
	t.Helper()
	h, err := productionApp(app).Handler(http.NewServeMux())
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func askReady(ctx context.Context, h http.Handler, method, path string) *httptest.ResponseRecorder {
	// A load balancer asks by address, without the headers of a proxy.
	r := httptest.NewRequestWithContext(ctx, method, path, nil)
	r.Host = "10.0.0.7:3000"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestReady(t *testing.T) {
	t.Parallel()
	private := errors.New("password of admin@db.internal refused")
	for _, tt := range []struct {
		name    string
		app     App
		method  string
		path    string
		status  int
		body    string
		reports int32
	}{
		{"ready", App{Ready: func(context.Context) error { return nil }}, "GET", "/ready", 200, "ready", 0},
		{"with a release", App{Ready: func(context.Context) error { return nil }, Release: "abc123"}, "GET", "/ready", 200, "ready abc123", 0},
		{"head", App{Ready: func(context.Context) error { return nil }}, "HEAD", "/ready", 200, "", 0},
		{"unavailable", App{Ready: func(context.Context) error { return private }, Release: "abc123"}, "GET", "/ready", 503, "unavailable", 1},
		{"panicked", App{Ready: func(context.Context) error { panic("oops") }}, "GET", "/ready", 503, "unavailable", 1},
		{"another method", App{Ready: func(context.Context) error { return nil }}, "POST", "/ready", 403, "", 0},
		{"another path", App{Ready: func(context.Context) error { return nil }}, "GET", "/ready/", 403, "", 0},
		{"not set", App{Release: "abc123"}, "GET", "/ready", 403, "", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var reports atomic.Int32
			ctx := report.WithSubscriber(t.Context(), "test", func(_ context.Context, e report.Event) { reports.Add(1) })
			w := askReady(ctx, readyHandler(t, tt.app), tt.method, tt.path)
			if w.Code != tt.status || tt.status != 403 && w.Body.String() != tt.body || reports.Load() != tt.reports {
				t.Errorf("%d %q, %d reports", w.Code, w.Body, reports.Load())
			}
			if tt.status != 403 && w.Header().Get("Cache-Control") != "no-store" {
				t.Error(w.Header())
			}
		})
	}
}

// Anyone can ask, so many requests cost one check a second, and one report a minute.
func TestReadySharesChecks(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var checks, reports atomic.Int32
		down := errors.New("down")
		h := readyHandler(t, App{Ready: func(context.Context) error {
			checks.Add(1)
			time.Sleep(100 * time.Millisecond)
			return down
		}})
		ctx := report.WithSubscriber(t.Context(), "test", func(context.Context, report.Event) { reports.Add(1) })
		ask := func(want int32, wantReports int32) {
			t.Helper()
			var group sync.WaitGroup
			for range 20 {
				group.Go(func() {
					if w := askReady(ctx, h, "GET", "/ready"); w.Code != 503 {
						t.Error(w.Code)
					}
				})
			}
			group.Wait()
			if checks.Load() != want || reports.Load() != wantReports {
				t.Errorf("%d checks and %d reports, not %d and %d", checks.Load(), reports.Load(), want, wantReports)
			}
		}
		ask(1, 1)
		ask(1, 1)
		time.Sleep(readyFor)
		ask(2, 1)
		time.Sleep(readyReports)
		ask(3, 2)
	})
}

// The first caller may leave before the check ends. The others still get its answer.
func TestReadyCallerLeaves(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := readyHandler(t, App{Ready: func(ctx context.Context) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
				return nil
			}
		}})
		leaving, leave := context.WithCancel(t.Context())
		var group sync.WaitGroup
		group.Go(func() { askReady(leaving, h, "GET", "/ready") })
		synctest.Wait()
		group.Go(func() {
			if w := askReady(t.Context(), h, "GET", "/ready"); w.Code != 200 {
				t.Error(w.Code)
			}
		})
		synctest.Wait()
		leave()
		group.Wait()
	})
}

// A check that ignores its deadline must not hold up callers, or get company.
func TestReadyStuck(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var checks atomic.Int32
		release := make(chan struct{})
		h := readyHandler(t, App{Ready: func(context.Context) error {
			checks.Add(1)
			<-release
			return nil
		}})
		for _, wait := range []time.Duration{readyTimeout, 0, 0} {
			start := time.Now()
			if w := askReady(t.Context(), h, "GET", "/ready"); w.Code != 503 || time.Since(start) != wait {
				t.Error(w.Code, time.Since(start))
			}
		}
		close(release)
		synctest.Wait()
		// Its late answer says nothing about now.
		if w := askReady(t.Context(), h, "GET", "/ready"); w.Code != 503 || checks.Load() != 1 {
			t.Error(w.Code, checks.Load())
		}
		time.Sleep(readyFor)
		if w := askReady(t.Context(), h, "GET", "/ready"); w.Code != 200 || checks.Load() != 2 {
			t.Error(w.Code, checks.Load())
		}
	})
}
