package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"golang.org/x/crypto/bcrypt"
)

func TestMain(m *testing.M) {
	if chat.PasswordCost != bcrypt.DefaultCost {
		panic("unexpected default password cost")
	}
	chat.PasswordCost = bcrypt.MinCost
	os.Exit(m.Run())
}

type historyTrace struct {
	writer          *pgxpool.Pool
	calls           atomic.Int64
	beforeNeighbors func()
	reads           int
}

func (q *historyTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	q.calls.Add(1)
	if q.beforeNeighbors != nil && strings.HasPrefix(data.SQL, "SELECT") {
		q.reads++
		if q.reads == 2 {
			q.beforeNeighbors()
		}
	}
	return ctx
}

func (*historyTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// All messages share one timestamp so pagination must break ties by ID.
func longHistory(t testing.TB) (*pgxpool.Pool, chat.Visit, *historyTrace) {
	t.Helper()
	db := testdb.Postgres(t, os.DirFS("../db/migrate"))
	ctx := t.Context()
	device := chat.Device{IP: "127.0.0.1", UserAgent: "history"}
	token, err := chat.FirstRun(ctx, db, chat.Registration{Name: "Ada", EmailAddress: "ada@example.org", Password: "test-password"}, device)
	if err != nil {
		t.Fatal(err)
	}
	session, err := chat.Resume(ctx, db, token, device)
	if err != nil {
		t.Fatal(err)
	}
	visit, err := session.Visit(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `INSERT INTO messages(room_id,creator_id,body,created_at)
 SELECT 1,1,'post '||n,now() FROM generate_series(1,4001) n; ANALYZE messages`)
	if err != nil {
		t.Fatal(err)
	}
	trace := &historyTrace{writer: db}
	cfg := db.Config()
	cfg.ConnConfig.Tracer = trace
	reader, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reader.Close)
	return reader, visit, trace
}

func TestHistoryRefresh(t *testing.T) {
	t.Parallel()
	db, visit, trace := longHistory(t)
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/rooms/1/@2001", nil)
	ok, err := visit.Allowed(t.Context(), db)
	if err != nil || !ok || trace.calls.Load() != 1 {
		t.Fatal("authorization", ok, err, trace.calls.Load())
	}
	// The middle window has boosts on both sides of the anchor. Load
	// all their authors with a single additional query.
	if _, err := db.Exec(t.Context(), "INSERT INTO boosts(message_id,booster_id,content) SELECT id,1,'Hey!' FROM messages CROSS JOIN generate_series(1,3) WHERE id BETWEEN 1961 AND 2041"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		anchor                    string
		first, last, older, newer int64
		queries                   int64
	}{
		{"", 3962, 4001, 3962, 0, 3},
		{"1", 1, 41, 0, 41, 7},
		{"2001", 1961, 2041, 1961, 2041, 8},
		{"4001", 3961, 4001, 3961, 0, 7},
		{"5000", 3962, 4001, 3962, 0, 6},
	} {
		trace.calls.Store(0)
		req.SetPathValue("anchor", tc.anchor)
		p := page{Room: chat.Room{ID: 1}}
		p.Viewer.ID = 1
		if err := p.loadMessages(req, db); err != nil {
			t.Fatal(tc, err)
		}
		anchor, _ := strconv.ParseInt(tc.anchor, 10, 64)
		if anchor > 4001 {
			anchor = 0
		}
		if int64(len(p.Messages)) != tc.last-tc.first+1 || p.Anchor != anchor || p.Older != tc.older || p.Newer != tc.newer {
			t.Fatal(tc, len(p.Messages), p.Anchor, p.Older, p.Newer)
		}
		for i, m := range p.Messages {
			if anchor == 2001 && (len(m.Boosts) != 3 || m.Boosts[0].Booster.Name != "Ada") {
				t.Fatal("missing boost", m.ID)
			}
			if m.ID != tc.first+int64(i) || m.Creator == nil || m.Creator.ID != 1 {
				t.Fatal(tc, i, m.ID, m.Creator)
			}
		}
		if n := trace.calls.Load(); n != tc.queries {
			t.Fatalf("anchor %q used %d queries, want %d", tc.anchor, n, tc.queries)
		}
	}
	// Another viewer cannot retrieve either the anchor or its neighbors.
	req.SetPathValue("anchor", "2001")
	p := page{Room: chat.Room{ID: 1}}
	p.Viewer.ID = 2
	if err := p.loadMessages(req, db); err != nil || len(p.Messages) != 0 || p.Anchor != 0 {
		t.Fatal("inaccessible window", p.Anchor, len(p.Messages), err)
	}
}

// Use an offset into the entire ordered relation as the oracle for the
// two cursor reads. Repeated timestamps are common in bulk imports.
func TestRailsPermalink(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	ctx := t.Context()
	db, _, trace := longHistory(t)
	_, err := db.Exec(ctx, `INSERT INTO boosts(message_id,booster_id,content,created_at)
 SELECT id,1,'Hi',now() FROM messages CROSS JOIN generate_series(1,4)
 WHERE id IN (1960,1961,2001,2041,2042)`)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, "ruby", "-I"+root+"/activemodel/lib", "-I"+root+"/activerecord/lib", "-I"+root+"/activesupport/lib", "../testdata/permalink.rb")
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+db.Config().ConnString())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var want [][]int64
	if err := json.Unmarshal(out, &want); err != nil || len(want) != 81 {
		t.Fatal(err, len(want))
	}
	trace.calls.Store(0)
	rows, err := (chat.User{ID: 1}).MessagesAround(ctx, db, 1, 2001)
	if err != nil || len(rows) != len(want) || trace.calls.Load() != 8 {
		t.Fatal(err, len(rows), trace.calls.Load())
	}
	for i, m := range rows {
		got := []int64{m.ID, m.Creator.ID}
		for _, b := range m.Boosts {
			got = append(got, b.ID, b.Booster.ID)
		}
		if !slices.Equal(got, want[i]) {
			t.Fatalf("row %d: got %v, Rails %v", i, got, want[i])
		}
	}
}

// The delete cascades to the boosts. No committed state ever contains
// this anchor without both boosts.
func TestPermalinkSnapshot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _, trace := longHistory(t)
	_, err := db.Exec(ctx, "INSERT INTO boosts(message_id,booster_id,content) VALUES (2001,1,'Hi'), (2001,1,'Bye')")
	if err != nil {
		t.Fatal(err)
	}
	deleted := false
	trace.beforeNeighbors = func() {
		tag, err := trace.writer.Exec(ctx, "DELETE FROM messages WHERE id=2001")
		if err != nil || tag.RowsAffected() != 1 {
			t.Fatal(tag, err)
		}
		deleted = true
	}
	viewer := chat.User{ID: 1}
	rows, err := viewer.MessagesAround(ctx, db, 1, 2001)
	if err != nil || !deleted || len(rows) != 81 {
		t.Fatal(err, deleted, len(rows))
	}
	if m := rows[40]; m.ID != 2001 || len(m.Boosts) != 2 {
		t.Fatalf("anchor %d has %d boosts after concurrent deletion", m.ID, len(m.Boosts))
	}
	if _, err := viewer.MessagesAround(ctx, db, 1, 2001); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("later lookup: %v", err)
	}
}

func BenchmarkRoomHistory(b *testing.B) {
	db, visit, trace := longHistory(b)
	b.Run("Authorize", func(b *testing.B) {
		trace.calls.Store(0)
		for b.Loop() {
			if ok, err := visit.Allowed(b.Context(), db); err != nil || !ok {
				b.Fatal(ok, err)
			}
		}
		b.ReportMetric(float64(trace.calls.Load())/float64(b.N), "queries/op")
	})
	for _, tc := range []struct {
		name, anchor string
		rows         int
	}{{"Tail", "", 40}, {"Anchor", "2001", 81}} {
		b.Run(tc.name, func(b *testing.B) {
			req := httptest.NewRequestWithContext(b.Context(), "GET", "/rooms/1", nil)
			req.SetPathValue("anchor", tc.anchor)
			trace.calls.Store(0)
			for b.Loop() {
				p := page{Room: chat.Room{ID: 1}}
				p.Viewer.ID = 1
				if err := p.loadMessages(req, db); err != nil || len(p.Messages) != tc.rows {
					b.Fatal(len(p.Messages), err)
				}
			}
			b.ReportMetric(float64(trace.calls.Load())/float64(b.N), "queries/op")
		})
	}
}
