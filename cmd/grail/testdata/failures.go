// Copied into the PostgreSQL shop so every dependency must be public.
package web_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type cancelRollback struct{}

func (cancelRollback) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.EqualFold(q.SQL, "rollback") {
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		return ctx
	}
	return ctx
}

func (cancelRollback) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestShopRejection(t *testing.T) {
	for _, broken := range []bool{false, true} {
		for _, status := range []int{409, 422} {
			t.Run(fmt.Sprintf("%d/rollbackFailure=%t", status, broken), func(t *testing.T) {
				var events []report.Event
				ctx := report.WithSubscriber(t.Context(), "shop", func(_ context.Context, e report.Event) {
					events = append(events, e)
				})
				cfg, err := pgx.ParseConfig(os.Getenv("GRAIL_APP_TEST_URL"))
				if err != nil {
					t.Fatal(err)
				}
				if broken {
					cfg.Tracer = cancelRollback{}
				}
				db, err := pgx.ConnectConfig(ctx, cfg)
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close(context.Background())
				_, err = db.Exec(ctx, `CREATE TEMP TABLE members(email text UNIQUE, version int);
					INSERT INTO members VALUES ('ada@example.org', 2)`)
				if err != nil {
					t.Fatal(err)
				}
				rejected := func(err error) bool {
					if status == 409 {
						return errors.Is(err, record.ErrStale)
					}
					return pg.Constraint(err, pg.UniqueViolation, "members_email_key")
				}
				handler := web.ReportErrors(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					ctx := r.Context()
					err := pg.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
						if status == 422 {
							_, err := tx.Exec(ctx, "INSERT INTO members VALUES ('ada@example.org', 1)")
							return err
						}
						tag, err := tx.Exec(ctx, "UPDATE members SET version=2 WHERE version=1")
						if err == nil && tag.RowsAffected() == 0 {
							return record.ErrStale
						}
						return err
					})
					if err == nil {
						t.Fatal("write unexpectedly succeeded")
					}
					err = fmt.Errorf("save: %w", errors.Join(err, nil))
					if rejected(err) {
						w.WriteHeader(status)
						return
					}
					web.Failure(w, r, err)
				}))
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "POST", "/members", nil))
				if broken {
					var failure *pg.RollbackError
					if w.Code != 500 || len(events) != 1 || events[0].Handled ||
						!errors.As(events[0].Err, &failure) || !rejected(failure.OpErr) || rejected(events[0].Err) ||
						!errors.Is(events[0].Err, context.Canceled) {
						t.Fatalf("got %d with %d reports, want 500 with both causes", w.Code, len(events))
					}
				} else if w.Code != status || len(events) != 0 {
					t.Fatalf("got %d with %d reports", w.Code, len(events))
				}
			})
		}
	}
}
