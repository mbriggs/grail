package channels

import (
	"context"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/report"
)

func (c connection) presenceChannel(ctx context.Context, room int64) (actioncable.Channel, error) {
	visit, err := chat.Enter(ctx, c.db, c.token, room)
	if err != nil {
		return actioncable.Channel{}, err
	}
	return actioncable.Channel{
		Actions: map[string]actioncable.Action{
			"present": c.action(visit.Present),
			"absent":  c.action(visit.Absent),
			"refresh": c.action(visit.Refresh),
		},
		Close: func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			if err := visit.Leave(cleanup, c.db); err != nil {
				// A socket can outlive many visits. Keep errors local to this visit.
				report.Send(report.Scope(cleanup), err, report.Options{Source: "campfire.presence"})
			}
		},
	}, nil
}
