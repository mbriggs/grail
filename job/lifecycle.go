package job

import (
	"context"
	"fmt"

	"github.com/mbriggs/grail/internal/assert"
)

// ProcessInfo describes a running service. ID and Name identify a supervised
// worker, scheduler or dispatcher. Standalone services have no database registration.
type ProcessInfo struct {
	Kind        string
	Name        string
	ID          int64
	Concurrency int
	BatchSize   int // Dispatcher admission page size.
}

// ProcessHook runs synchronously. Stop hooks can overlap in-flight work.
// Shutdown hooks receive a context detached from service cancellation.
type ProcessHook func(context.Context, ProcessInfo) error

// Lifecycle belongs to one service configuration. Hooks run in slice order
// on each start, including replacements. Failures do not veto the next hook.
type Lifecycle struct {
	Start []ProcessHook
	Stop  []ProcessHook
	Exit  []ProcessHook
}

type lifetime struct {
	notify func(error)
	hooks  Lifecycle
	info   ProcessInfo
}

func (h Lifecycle) start(ctx context.Context, info ProcessInfo, notify func(error)) lifetime {
	info.Concurrency = max(1, info.Concurrency)
	r, _ := ctx.Value(registrationKey{}).(*registration)
	if r != nil {
		info.ID, info.Name = r.id, r.name
	}
	l := lifetime{hooks: h, info: info, notify: notify}
	l.run(ctx, "start", h.Start)
	if r != nil && r.ready != nil && ctx.Err() == nil {
		r.ready()
	}
	return l
}

func (l lifetime) stop(ctx context.Context) {
	l.run(context.WithoutCancel(ctx), "stop", l.hooks.Stop)
}

func (l lifetime) exit(ctx context.Context) {
	l.run(context.WithoutCancel(ctx), "exit", l.hooks.Exit)
}

func (l lifetime) run(ctx context.Context, phase string, hooks []ProcessHook) {
	for _, hook := range hooks {
		op := operationContext(ctx)
		if err := invokeProcessHook(op, hook, l.info); err != nil {
			threadError(op, "hook_"+phase, Event{ProcessName: l.info.Name, Err: err})
			l.notify(err)
		}
	}
}

func invokeProcessHook(ctx context.Context, h ProcessHook, info ProcessInfo) (err error) {
	defer func() {
		v := recover()
		assert.Rethrow(v)
		if v == nil {
			return
		}
		if cause, ok := v.(error); ok {
			err = cause
			return
		}
		err = fmt.Errorf("job: process hook panicked (%T)", v)
	}()
	return h(ctx, info)
}
