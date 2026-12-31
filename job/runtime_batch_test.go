package job

import (
	"context"
	"testing"
	"time"

	"github.com/mbriggs/grail/record"
)

// The dispatcher sweeps batches every ten minutes. A running app mustn't depend on that.
func TestRuntimeFinishesBatch(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, _ engine, db record.DB) {
		const members Queue[int] = "members"
		const finish Queue[BatchResult] = "finish"
		ctx, stop := context.WithCancel(t.Context())
		finished := make(chan BatchResult, 1)
		swept := make(chan struct{}, 1)
		runtime := Runtime{
			Handlers: []Handler{
				members.Handle(func(context.Context, int64, int) error { return nil }),
				finish.Handle(func(_ context.Context, _ int64, r BatchResult) error { finished <- r; return nil }),
			},
			Worker: Worker{Interval: 10 * time.Millisecond, Queues: []Poll{func(context.Context) (bool, error) {
				select {
				case swept <- struct{}{}:
				default:
				}
				return false, nil
			}}},
		}
		done := make(chan error, 1)
		go func() { done <- runtime.Run(ctx, db) }()
		defer func() { stop(); check(t, <-done) }()
		<-swept
		time.Sleep(200 * time.Millisecond) // The dispatcher's first sweep is over by then.
		id, err := StartBatch(ctx, db, BatchOptions{OnFinish: BatchCallback{Queue: finish}}, func(tx record.Tx, id BatchID) error {
			return members.EnqueueWith(ctx, tx, 1, Options{Batch: id})
		})
		check(t, err)
		select {
		case r := <-finished:
			if r.ID != id {
				t.Errorf("finished batch %d, want %d", r.ID, id)
			}
		case <-time.After(10 * time.Second):
			t.Error("no callback")
		}
	})
}
