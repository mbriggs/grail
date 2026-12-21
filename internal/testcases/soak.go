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
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/report"
)

func resources(t *testing.T) sample {
	t.Helper()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	s := sample{goroutines: runtime.NumGoroutine(), files: descriptors(), heap: m.HeapAlloc, committed: m.Sys - m.HeapReleased}
	if runtime.GOOS == "linux" {
		data, err := os.ReadFile("/proc/self/statm")
		if err != nil {
			t.Fatal(err)
		}
		var total, pages uint64
		if _, err := fmt.Sscan(string(data), &total, &pages); err != nil {
			t.Fatal(err)
		}
		pageSize := os.Getpagesize()
		if pageSize <= 0 {
			t.Fatalf("nonpositive page size %d", pageSize)
			return sample{}
		}
		bytesPerPage := uint64(pageSize)
		if pages > ^uint64(0)/bytesPerPage {
			t.Fatalf("invalid resident size of %d pages at %d bytes each", pages, pageSize)
		}
		s.rss = pages * bytesPerPage
		if s.files < 0 {
			t.Fatal("cannot sample open descriptors")
		}
	}
	return s
}

// SoakTask identifies a concurrent operation in a load test.
type SoakTask struct {
	Run  func(context.Context, string) error
	Name string
}

// Capture unfinished work before cancellation unwinds the workers' stacks.
func soakRound(parent context.Context, base string, tasks []SoakTask, slow func(string)) error {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	warning := time.NewTimer(4 * time.Second)
	defer warning.Stop()
	type outcome struct {
		err   error
		index int
	}
	done := make(chan outcome, len(tasks))
	pending := make([]string, len(tasks))
	for i, task := range tasks {
		pending[i] = task.Name
		go func() {
			// A test helper can call FailNow, which exits this goroutine via runtime.Goexit.
			result := outcome{index: i, err: errors.New("exited without returning")}
			defer func() { done <- result }()
			result.err = task.Run(ctx, base)
		}()
	}
	waiting := func() string {
		var names []string
		for _, name := range pending {
			if name != "" {
				names = append(names, name)
			}
		}
		return strings.Join(names, ", ")
	}
	var failures []error
	for left := len(tasks); left > 0; {
		select {
		case res := <-done:
			if res.err != nil {
				failures = append(failures, fmt.Errorf("%s: %w", pending[res.index], res.err))
			}
			pending[res.index] = ""
			left--
		case <-warning.C:
			slow(waiting())
		case <-ctx.Done():
			return errors.Join(ctx.Err(), fmt.Errorf("still waiting for %s", waiting()), errors.Join(failures...))
		}
	}
	return errors.Join(ctx.Err(), errors.Join(failures...))
}

// Soak runs a bounded number of requests per second. Sample between rounds,
// with no clients in flight. Keep warm pools open in both measurements.
func Soak(t *testing.T, app http.Handler, paths []string, cookie *http.Cookie, background ...SoakTask) {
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
	for i, path := range paths {
		tasks = append(tasks, SoakTask{Name: fmt.Sprintf("GET %s #%d", path, i+1), Run: func(ctx context.Context, base string) error {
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
		}})
	}
	number := 0
	round := func() {
		number++
		slow := func(names string) {
			stack := make([]byte, 1<<20)
			n := runtime.Stack(stack, true)
			t.Logf("round %d waiting for %s after 4s\n%s", number, names, stack[:n])
		}
		if err := soakRound(observe(t.Context()), server.URL, tasks, slow); err != nil {
			t.Fatalf("round %d: %v", number, err)
		}
		if t.Failed() {
			t.FailNow()
		}
	}
	for range 10 {
		round()
	}
	baseline := resources(t)
	t.Logf("soak race=%t baseline %+v", soakRace, baseline)
	peak := baseline
	sampleWindow := soakMetrics(t)
	sampleWindow(0, nil, baseline)
	window := 0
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
			peak.committed = max(peak.committed, now.committed)
			peak.rss = max(peak.rss, now.rss)
			if len(rounds)%3000 == 0 {
				t.Logf("after %d rounds, resources %+v", len(rounds), now)
			}
			sampleWindow(len(rounds), rounds[window:], now)
			window = len(rounds)
			if resource := now.exceeded(baseline, soakRace); resource != "" {
				t.Fatalf("%s growth after %d rounds: %+v -> %+v", resource, len(rounds), baseline, now)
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

// Each app runs in its own test process. Save windowed latency so a slow
// final hour cannot hide behind the cumulative percentile.
func soakMetrics(t *testing.T) func(int, []time.Duration, sample) {
	t.Helper()
	if os.Getenv("GRAIL_SOAK_METRICS") != "1" {
		return func(int, []time.Duration, sample) {}
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(os.TempDir(), "soak")
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(filepath.Dir(wd))
	f, err := os.OpenFile(filepath.Join(dir, name+".jsonl"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600) //nolint:gosec // Private verification container.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { Close(t, f) })
	start := time.Now()
	return func(round int, window []time.Duration, s sample) {
		var p99 time.Duration
		if len(window) > 0 {
			slices.Sort(window)
			p99 = window[(len(window)*99-1)/100]
		}
		if _, err := fmt.Fprintf(f, `{"elapsed_ms":%d,"rounds":%d,"p99_us":%d,"rss":%d,"heap":%d,"committed":%d,"goroutines":%d,"fds":%d}`+"\n", time.Since(start).Milliseconds(), round, p99.Microseconds(), s.rss, s.heap, s.committed, s.goroutines, s.files); err != nil {
			t.Fatal(err)
		}
	}
}
