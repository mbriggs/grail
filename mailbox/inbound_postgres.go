package mailbox

import (
	"context"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
)

func enqueuePostgres(ctx context.Context, tx record.Tx, id int64) error {
	return route.Enqueue(ctx, tx, id)
}

func (r Router) pollPostgres(db record.DB, process func(context.Context, record.Tx, int64, int64) error) (job.Poll, error) {
	runner := job.Runner[int64]{Queue: route, Rules: []job.Rule[int64]{
		{Match: bounceOnly, Discard: true, Handle: terminal("bounced")},
		{Name: "delivery", Match: func(error) bool { return true }, Attempts: r.Attempts, Wait: r.Wait, Handle: terminal("failed")},
	}}
	return runner.HandleTx(process).Poll(db)
}
