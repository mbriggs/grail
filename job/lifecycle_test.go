package job

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"grail/internal/testdb"
	"grail/report"
)

func TestSolidQueueLifecycle(t *testing.T) {
	t.Parallel()
	root, support := os.Getenv("GRAIL_SOLID_QUEUE_ROOT"), os.Getenv("GRAIL_ACTIVE_SUPPORT_LIB")
	if root == "" || support == "" {
		t.Skip("set GRAIL_SOLID_QUEUE_ROOT and GRAIL_ACTIVE_SUPPORT_LIB for live lifecycle comparison")
	}
	out, err := exec.CommandContext(t.Context(), "ruby", "-I"+support, "-I"+filepath.Join(root, "lib"), "-e", `
require "active_support"
require "active_support/core_ext/module/attribute_accessors"
require "solid_queue/lifecycle_hooks"
require "solid_queue/app_executor"
module SolidQueue
  def self.instrument(event, error:)
    puts "#{event} #{error.message}"
  end
  def self.on_thread_error
    ->(error) { puts error.message }
  end
end
class Service
  include SolidQueue::LifecycleHooks
  include SolidQueue::AppExecutor
end
Service.on_start { puts "start" }
Service.on_start { raise "unavailable" }
Service.on_start { raise "broken" }
Service.on_start { puts "ready" }
Service.on_stop { raise "unavailable" }
Service.on_stop { puts "stop" }
Service.on_exit { raise "broken" }
Service.on_exit { puts "exit" }
service = Service.new
service.send(:run_start_hooks)
puts "poll"
service.send(:run_stop_hooks)
service.send(:run_exit_hooks)
`).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	var got strings.Builder
	mark := func(name string) ProcessHook {
		return func(_ context.Context, p ProcessInfo) error {
			if p != (ProcessInfo{Kind: "worker", Concurrency: 1}) {
				t.Fatal(p)
			}
			fmt.Fprintln(&got, name)
			return nil
		}
	}
	var failures []string
	ctx := report.WithSubscriber(t.Context(), "test", func(_ context.Context, e report.Event) { failures = append(failures, e.Fields["operation"]) })
	ctx = WithObserver(ctx, func(_ context.Context, e Event) {
		if e.Kind == ThreadError {
			fmt.Fprintln(&got, "thread_error", e.Err)
		}
	})
	fail := func(context.Context, ProcessInfo) error { return errors.New("unavailable") }
	broken := func(context.Context, ProcessInfo) error { panic(errors.New("broken")) }
	w := Worker{Queues: []Poll{func(context.Context) (bool, error) { fmt.Fprintln(&got, "poll"); return false, nil }},
		OnError: func(err error) { fmt.Fprintln(&got, err) },
		Lifecycle: Lifecycle{
			Start: []ProcessHook{mark("start"), fail, broken, mark("ready")},
			Stop:  []ProcessHook{fail, mark("stop")},
			Exit:  []ProcessHook{broken, mark("exit")},
		}}
	check(t, w.Drain(ctx))
	if string(out) != got.String() || !slices.Equal(failures, []string{"hook_start", "hook_start", "hook_stop", "hook_exit"}) {
		t.Fatalf("Solid Queue %q, Grail %q, reports %v", out, got.String(), failures)
	}
}

func TestWorkerLifecycleDrain(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	stopped := make(chan struct{})
	finished := make(chan struct{})
	var exited bool
	w := Worker{Grace: time.Second, Queues: []Poll{func(work context.Context) (bool, error) {
		cancel()
		select {
		case <-stopped:
		case <-work.Done():
			t.Error("grace expired before stop hook")
		}
		close(finished)
		return false, nil
	}},
		Lifecycle: Lifecycle{
			Stop: []ProcessHook{func(ctx context.Context, p ProcessInfo) error {
				if ctx.Err() != nil {
					t.Error(ctx.Err())
				}
				close(stopped)
				return nil
			}},
			Exit: []ProcessHook{func(ctx context.Context, p ProcessInfo) error {
				select {
				case <-finished:
					exited = true
				default:
					t.Error("exit before drain")
				}
				return nil
			}},
		}}
	check(t, w.Run(ctx))
	if !exited {
		t.Fatal("exit hook missing")
	}
}

func TestSupervisedLifecycle(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	var mu sync.Mutex
	phases := map[ProcessInfo][]string{}
	started := make(chan struct{}, 2)
	hook := func(phase string) ProcessHook {
		return func(ctx context.Context, p ProcessInfo) error {
			mu.Lock()
			defer mu.Unlock()
			phases[p] = append(phases[p], phase)
			if phase == "start" && p.Kind != "supervisor" {
				started <- struct{}{}
			}
			if phase == "exit" && p.Kind == "supervisor" {
				rows, err := Processes(ctx, db)
				if err != nil || len(rows) != 0 {
					t.Error(rows, err)
				}
			}
			return nil
		}
	}
	h := Lifecycle{Start: []ProcessHook{hook("start")}, Stop: []ProcessHook{hook("stop")}, Exit: []ProcessHook{hook("exit")}}
	s := Supervisor{Lifecycle: h}
	w := Worker{Queues: []Poll{func(context.Context) (bool, error) { return false, nil }}, Concurrency: 3, Lifecycle: h}
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, db, w.Process("mail"), Scheduler{Lifecycle: h}.Process("schedule")) }()
	for range 2 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("children failed to start")
		}
	}
	cancel()
	check(t, <-done)
	if len(phases) != 3 {
		t.Fatal(phases)
	}
	for p, seq := range phases {
		if !slices.Equal(seq, []string{"start", "stop", "exit"}) {
			t.Fatal(p, seq)
		}
		switch p.Kind {
		case "worker":
			if p.Name != "mail" || p.ID <= 0 || p.Concurrency != 3 {
				t.Fatal(p)
			}
		case "scheduler":
			if p.Name != "schedule" || p.ID <= 0 || p.Concurrency != 1 {
				t.Fatal(p)
			}
		case "supervisor":
			if p.ID != 0 || p.Concurrency != 2 {
				t.Fatal(p)
			}
		default:
			t.Fatal(p)
		}
	}
}

func TestLifecycleFailedBoot(t *testing.T) {
	t.Parallel()
	unexpected := []ProcessHook{func(_ context.Context, p ProcessInfo) error {
		t.Errorf("hook ran on failed boot: %v", p)
		return nil
	}}
	h := Lifecycle{Start: unexpected, Stop: unexpected, Exit: unexpected}
	ctx := t.Context()
	if err := (Worker{Lifecycle: h}).Run(ctx); err == nil {
		t.Fatal("unconfigured worker started")
	}
	db := testdb.Postgres(t, Migrations())
	s := Scheduler{Lifecycle: h, Static: []Task{{}}}
	if err := s.Run(ctx, db); err == nil {
		t.Fatal("invalid schedule synchronized")
	}
	if err := (Supervisor{Lifecycle: h}).Run(ctx, db, s.Process("clock")); err == nil {
		t.Fatal("registered with invalid schedule")
	}
}

func TestLifecycleShutdownFailure(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var phases []string
	failure := errors.New("cleanup failed")
	ctx = report.WithSubscriber(report.Scope(ctx), "test", func(ctx context.Context, e report.Event) {
		if ctx.Err() != nil || e.Handled || !errors.Is(e.Err, failure) {
			t.Error(ctx.Err(), e.Handled, e.Err)
		}
		phases = append(phases, e.Fields["operation"])
	})
	fail := func(context.Context, ProcessInfo) error { return failure }
	broken := func(context.Context, ProcessInfo) error { panic(failure) }
	cleanup := func(context.Context, ProcessInfo) error {
		phases = append(phases, "cleanup")
		return nil
	}
	w := Worker{
		Queues:    []Poll{func(context.Context) (bool, error) { cancel(); return false, nil }},
		Lifecycle: Lifecycle{Stop: []ProcessHook{fail, cleanup}, Exit: []ProcessHook{broken, cleanup}},
		OnError:   func(error) { phases = append(phases, "notify") },
	}
	check(t, w.Run(ctx))
	if !slices.Equal(phases, []string{"hook_stop", "notify", "cleanup", "hook_exit", "notify", "cleanup"}) {
		t.Fatal(phases)
	}
}
