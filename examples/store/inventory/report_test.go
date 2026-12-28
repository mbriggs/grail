package inventory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/report"
)

func TestRestockReporting(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"unavailable", "unknown", "panic"} {
		t.Run(mode, func(t *testing.T) {
			db := testdb.Postgres(t, os.DirFS("../db/migrate"))
			records := pg.Wrap(db)
			sub := enqueueRestockMail(t, records, "private-product", "private-buyer@example.org")
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			ctx := job.WithObserver(t.Context(), job.LogEvents(logger))
			ctx = report.WithFields(ctx, report.Fields{"authorization": "private-bearer"})
			ctx = report.WithSubscriber(ctx, "log", report.Log(logger, "queue", "attempt", "job_id"))
			m := RestockMailer{Origin: "https://store.example.org", From: "alerts@example.org", Send: func(_ context.Context, wire []byte) error {
				detail := "private-provider " + sub.Token + " " + string(wire)
				switch mode {
				case "unavailable":
					return fmt.Errorf("%s: %w", detail, ErrMailUnavailable)
				case "panic":
					panic(detail)
				default:
					return errors.New(detail)
				}
			}}
			attempts := 1
			if mode == "unavailable" {
				attempts = 2
			}
			for i := 1; i <= attempts; i++ {
				logs.Reset()
				worked, err := pollRestock(ctx, records, m)
				if !worked || err == nil || errors.Is(err, ErrMailUnavailable) != (mode == "unavailable") {
					t.Fatal("wrong retry class")
				}
				var last string
				var parked bool
				if e := db.QueryRow(ctx, "SELECT last_error, failed_at IS NOT NULL FROM grail_jobs.pending WHERE queue=$1", string(restocks)).Scan(&last, &parked); e != nil {
					t.Fatal(e)
				}
				// Without a clear answer the message may be out, so the job doesn't try again.
				if last == "" || parked != (i == attempts) {
					t.Fatal("wrong failure state")
				}
				for sink, value := range map[string]string{"logs": logs.String(), "last_error": last, "returned error": err.Error()} {
					if strings.Contains(value, "private-") || strings.Contains(value, sub.Token) {
						t.Errorf("attempt %d leaked provider details in %s", i, sink)
					}
				}
				if !strings.Contains(logs.String(), `"queue":"stockroom.restock"`) || !strings.Contains(logs.String(), `"cause_type"`) {
					t.Error("missing operational detail")
				}
				if mode == "unavailable" {
					for _, want := range []string{`"source":"application.active_job"`, fmt.Sprintf(`"handled":%t`, !parked), fmt.Sprintf(`"attempt":"%d"`, i)} {
						if strings.Count(logs.String(), want) != 1 {
							t.Errorf("expected one %s", want)
						}
					}
				}
			}
		})
	}
}
