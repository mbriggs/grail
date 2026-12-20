//go:build soak

package testcases

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/report"
)

type sample struct {
	goroutines, files int
	heap, rss         uint64
}

func resources(t *testing.T) sample {
	t.Helper()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	s := sample{goroutines: runtime.NumGoroutine(), files: descriptors(), heap: m.HeapAlloc}
	if runtime.GOOS == "linux" {
		data, err := os.ReadFile("/proc/self/statm")
		if err != nil {
			t.Fatal(err)
		}
		var total, pages uint64
		if _, err := fmt.Sscan(string(data), &total, &pages); err != nil {
			t.Fatal(err)
		}
		s.rss = pages * uint64(os.Getpagesize())
		if s.files < 0 {
			t.Fatal("cannot sample open descriptors")
		}
	}
	return s
}

// Soak runs a bounded number of requests per second. Sample between rounds,
// with no clients in flight. Keep warm pools open in both measurements.
func Soak(t *testing.T, app http.Handler, paths []string, cookie *http.Cookie, background ...func(context.Context, string) error) {
	t.Helper()
	duration, err := time.ParseDuration(os.Getenv("GRAIL_SOAK"))
	if err != nil || duration < time.Second {
		t.Fatal("set GRAIL_SOAK to at least 1s")
	}
	observe := func(ctx context.Context) context.Context {
		return report.WithSubscriber(ctx, "soak", func(_ context.Context, event report.Event) {
			if !event.Handled {
				t.Errorf("unhandled report from %s: %v", event.Source, event.Err)
			}
		})
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app.ServeHTTP(w, r.WithContext(observe(r.Context())))
	}))
	defer server.Close()
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	tasks := slices.Clone(background)
	for _, path := range paths {
		tasks = append(tasks, func(ctx context.Context, base string) error {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
			if err != nil {
				return err
			}
			if cookie != nil {
				req.AddCookie(cookie)
			}
			resp, err := client.Do(req)
			if err != nil {
				return err
			}
			_, readErr := io.Copy(io.Discard, resp.Body)
			closeErr := resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("%s: %s", path, resp.Status)
			}
			return errors.Join(readErr, closeErr)
		})
	}
	round := func() {
		ctx, cancel := context.WithTimeout(observe(t.Context()), 5*time.Second)
		defer cancel()
		done := make(chan error, len(tasks))
		for _, task := range tasks {
			go func() { done <- task(ctx, server.URL) }()
		}
		var failures []string
		for range tasks {
			select {
			case err := <-done:
				if err != nil {
					failures = append(failures, err.Error())
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
		if len(failures) > 0 {
			t.Fatal(strings.Join(failures, "\n"))
		}
		if t.Failed() {
			t.FailNow()
		}
	}
	for range 10 {
		round()
	}
	baseline := resources(t)
	peak := baseline
	start := time.Now()
	var rounds []time.Duration
	for time.Since(start) < duration {
		before := time.Now()
		round()
		rounds = append(rounds, time.Since(before))
		time.Sleep(time.Until(before.Add(100 * time.Millisecond)))
		if len(rounds)%300 == 0 || time.Since(start) >= duration {
			now := resources(t)
			peak.goroutines = max(peak.goroutines, now.goroutines)
			peak.files = max(peak.files, now.files)
			peak.heap = max(peak.heap, now.heap)
			peak.rss = max(peak.rss, now.rss)
			if len(rounds)%3000 == 0 {
				t.Logf("after %d rounds, resources %+v", len(rounds), now)
			}
			if now.goroutines > baseline.goroutines+5 || now.files > baseline.files+6 || now.heap > baseline.heap+32<<20 || now.rss > baseline.rss+256<<20 {
				t.Fatalf("resource growth after %d rounds: %+v -> %+v", len(rounds), baseline, now)
			}
		}
	}
	slices.Sort(rounds)
	p99 := rounds[(len(rounds)*99-1)/100]
	t.Logf("%d rounds, p99 %s, resources %+v -> %+v, peak %+v", len(rounds), p99, baseline, resources(t), peak)
	if p99 > 2*time.Second {
		t.Fatalf("round p99 %s exceeds 2s", p99)
	}
}
