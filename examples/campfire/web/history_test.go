package web

import (
	"net/http/httptest"
	"os"
	"strconv"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/chat"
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

// All messages share one timestamp so pagination must break ties by ID.
func longHistory(t testing.TB) (*countedQueries, chat.Visit) {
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
	return &countedQueries{DB: db}, visit
}

func TestHistoryRefresh(t *testing.T) {
	t.Parallel()
	db, visit := longHistory(t)
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/rooms/1/@2001", nil)
	ok, err := visit.Allowed(t.Context(), db)
	if err != nil || !ok || db.calls.Load() != 1 {
		t.Fatal("authorization", ok, err, db.calls.Load())
	}
	// The middle window has boosts on both sides of the anchor. Load
	// all their authors with a single additional query.
	if _, err := db.Exec(t.Context(), "INSERT INTO boosts(message_id,booster_id,content) SELECT id,1,'Hey!' FROM messages WHERE id BETWEEN 1961 AND 2041"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		anchor                    string
		first, last, older, newer int64
		queries                   int64
	}{
		{"", 3962, 4001, 3962, 0, 3},
		{"1", 1, 41, 0, 41, 5},
		{"2001", 1961, 2041, 1961, 2041, 6},
		{"4001", 3961, 4001, 3961, 0, 5},
		{"5000", 3962, 4001, 3962, 0, 4},
	} {
		db.calls.Store(0)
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
			if anchor == 2001 && (len(m.Boosts) != 1 || m.Boosts[0].Booster.Name != "Ada") {
				t.Fatal("missing boost", m.ID)
			}
			if m.ID != tc.first+int64(i) || m.Creator == nil || m.Creator.ID != 1 {
				t.Fatal(tc, i, m.ID, m.Creator)
			}
		}
		if n := db.calls.Load(); n != tc.queries {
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

func BenchmarkRoomHistory(b *testing.B) {
	db, visit := longHistory(b)
	b.Run("Authorize", func(b *testing.B) {
		db.calls.Store(0)
		for b.Loop() {
			if ok, err := visit.Allowed(b.Context(), db); err != nil || !ok {
				b.Fatal(ok, err)
			}
		}
		b.ReportMetric(float64(db.calls.Load())/float64(b.N), "queries/op")
	})
	for _, tc := range []struct {
		name, anchor string
		rows         int
	}{{"Tail", "", 40}, {"Anchor", "2001", 81}} {
		b.Run(tc.name, func(b *testing.B) {
			req := httptest.NewRequestWithContext(b.Context(), "GET", "/rooms/1", nil)
			req.SetPathValue("anchor", tc.anchor)
			db.calls.Store(0)
			for b.Loop() {
				p := page{Room: chat.Room{ID: 1}}
				p.Viewer.ID = 1
				if err := p.loadMessages(req, db); err != nil || len(p.Messages) != tc.rows {
					b.Fatal(len(p.Messages), err)
				}
			}
			b.ReportMetric(float64(db.calls.Load())/float64(b.N), "queries/op")
		})
	}
}
