package main

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/campfirepg/web"
)

type roomQueries struct{ atomic.Int64 }

func (q *roomQueries) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	q.Add(1)
	return ctx
}

func (*roomQueries) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// A full page needs the same preloads as one message. Include creators,
// boosters and distinct shortcode lookups in every nonempty sample.
func TestTimelineQueries(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	_, path := installed(t, db)
	var queries roomQueries
	cfg := db.Config()
	cfg.ConnConfig.Tracer = &queries
	app, err := pgxpool.NewWithConfig(ctx, cfg)
	check(t, err)
	defer app.Close()
	member := newBrowser(web.Routes(app))
	expect(t, member.request(path, nil, nil), 200, "")
	data := signup()
	data.Set("user[name]", "Bea")
	data.Set("user[email_address]", "bea@example.org")
	expect(t, member.request(path, data, nil), 302, "/")

	var baseline int64
	n := 0
	for _, size := range []int{0, 1, chat.PageSize / 2, chat.PageSize, chat.PageSize + 1} {
		for n < size {
			author, booster := chat.User{ID: 1}, chat.User{ID: 2}
			if n%2 == 1 {
				author, booster = booster, author
			}
			m, err := author.Post(ctx, db, 1, chat.Post{Body: fmt.Sprintf("Hello :item%d:", n), Imported: true})
			check(t, err)
			check(t, booster.BoostMessage(ctx, db, 1, m.ID, "Nice"))
			n++
		}
		for pass := range 2 {
			queries.Store(0)
			w := member.request("/rooms/1", nil, nil)
			expect(t, w, 200, "")
			count := queries.Load()
			t.Logf("%d messages, pass %d: %d queries", size, pass, count)
			body := w.Body.String()
			visible := min(size, chat.PageSize)
			if strings.Count(body, `<article id="message-`) != visible || strings.Count(body, `<campfire-boost `) != visible {
				t.Fatalf("expected %d messages with boosts", visible)
			}
			if size == 1 && pass == 0 {
				baseline = count
			}
			if count == 0 || size > 0 && count > baseline {
				t.Fatalf("timeline of %d: %d queries, one message took %d", size, count, baseline)
			}
		}
	}
}
