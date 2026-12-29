package job

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
)

// A tracker that subscribes to reports hears of each job that gives up, once, and not of
// those that will be tried again.
func TestGiveUpReports(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, _ engine, db record.DB) {
		broken := errors.New("broken")
		for name, runner := range map[string]Runner[string]{
			"last attempt": {Queue: lanes, Attempts: 1},
			"rule":         {Queue: lanes, Attempts: 5, Rules: []Rule[string]{{Name: "stop", Match: func(error) bool { return true }, Attempts: 1}}},
			// The cases share a queue. After the default second, a later one would run this again.
			"retried":     {Queue: lanes, Attempts: 2, Wait: time.Hour},
			"with OnStop": {Queue: lanes, Attempts: 1, OnStop: func(context.Context, record.Tx, *string, Stop) error { return nil }},
		} {
			for kind, handler := range map[string]Handler{
				"outside":     runner.Handle(func(context.Context, int64, string) error { return broken }),
				"transaction": runner.HandleTx(func(context.Context, record.Tx, int64, string) error { return broken }),
				"panic":       runner.Handle(func(context.Context, int64, string) error { panic(broken) }),
			} {
				var got []report.Event
				ctx := report.WithSubscriber(t.Context(), "tracker", func(_ context.Context, e report.Event) { got = append(got, e) })
				check(t, lanes.Submit(ctx, db, name))
				poll, err := handler.Poll(db)
				check(t, err)
				if err := (Worker{Queues: []Poll{poll}, OnError: func(error) {}}).Drain(ctx); err != nil && !strings.Contains(err.Error(), "broken") {
					t.Fatal(name, kind, err)
				}
				if name == "retried" {
					if len(got) != 0 {
						t.Errorf("%s, %s: reported a job that has another attempt: %v", name, kind, got[0].Err)
					}
				} else if len(got) != 1 {
					t.Errorf("%s, %s: %d reports", name, kind, len(got))
				} else if e := got[0]; e.Handled || e.Source != "application.active_job" || e.Fields["queue"] != "lanes" || e.Fields["job_id"] == "" || e.Fields["attempt"] != "1" || !strings.Contains(e.Err.Error(), "broken") {
					t.Errorf("%s, %s: %+v", name, kind, e.Fields)
				} else if at := strings.Contains(string(e.Stack), "\npanic("); at != (kind == "panic") || strings.Contains(e.Message(), "goroutine ") {
					t.Errorf("%s, %s: %s at %s", name, kind, e.Message(), e.Stack)
				}
			}
		}
	})
}
