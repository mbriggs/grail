package cable

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
)

type pollReader struct {
	Reader
	read  func(context.Context, int) ([]Message, error)
	calls int
}

func (p *pollReader) Read(ctx context.Context, _ string, _ int64, _ int) ([]Message, error) {
	p.calls++
	return p.read(ctx, p.calls)
}

func TestSharedFanout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var hub Hub
		gate := make(chan struct{})
		db := &pollReader{read: func(ctx context.Context, n int) ([]Message, error) {
			if n == 1 {
				select {
				case <-gate:
					return nil, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return []Message{{1, []byte("one")}, {2, []byte("two")}}, nil
		}}
		l := &Listener{Source: db, Hub: &hub, PollInterval: time.Hour}
		const count = 100
		subs := make([]*Subscription, count)
		done := make(chan error, count)
		for i := range subs {
			sub, err := l.Resume("room", 0)
			if err != nil {
				t.Fatal(err)
			}
			subs[i] = sub
			go func() {
				m, err := sub.Next(t.Context())
				if err == nil {
					if string(m.Payload) != "one" {
						err = errors.New("shared payload mutation")
					}
					m.Payload[0] = '!'
				}
				done <- err
			}()
		}
		synctest.Wait()
		if db.calls != 1 || len(hub.topics["room"]) != 1 {
			t.Fatal(db.calls, len(hub.topics))
		}
		subs[0].Close()
		if err := <-done; !errors.Is(err, io.EOF) {
			t.Fatal(err)
		}
		// Reconnect while the initial query still has an old snapshot.
		hub.Signal("")
		synctest.Wait()
		close(gate)
		for range count - 1 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		for _, sub := range subs[1:] {
			m, err := sub.Next(t.Context())
			if err != nil || string(m.Payload) != "two" {
				t.Fatal(m, err)
			}
			m.Payload[0] = '!'
			sub.Close()
		}
		synctest.Wait()
		if db.calls != 2 || l.running || len(hub.topics) != 0 || len(l.waiting) != 0 {
			t.Fatal(db.calls, l.running, hub.topics)
		}
	})
}

func TestLastSubscriberCancelsBlockedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var stopped error
		db := &pollReader{read: func(ctx context.Context, _ int) ([]Message, error) {
			<-ctx.Done()
			stopped = ctx.Err()
			return nil, stopped
		}}
		l := &Listener{Source: db}
		subscribe := func() *Subscription {
			sub, err := l.Resume("room", 0)
			if err != nil {
				t.Fatal(err)
			}
			go func() {
				if _, err := sub.Next(t.Context()); !errors.Is(err, io.EOF) {
					t.Error(err)
				}
			}()
			return sub
		}
		first, last := subscribe(), subscribe()
		synctest.Wait()
		first.Close()
		synctest.Wait()
		if db.calls != 1 || stopped != nil {
			t.Fatalf("shared read interrupted with one subscriber left: calls=%d err=%v", db.calls, stopped)
		}
		last.Close()
		synctest.Wait()
		if !errors.Is(stopped, context.Canceled) || l.running {
			t.Fatalf("last close left read pending: err=%v running=%t", stopped, l.running)
		}
	})
}

func TestSharedCancelRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sentinel := errors.New("disconnected")
		db := &pollReader{read: func(ctx context.Context, n int) ([]Message, error) {
			switch n {
			case 1:
				<-ctx.Done()
				return nil, ctx.Err()
			case 2:
				return nil, sentinel
			case 3:
				return nil, nil
			default:
				return []Message{{1, []byte("ok")}}, nil
			}
		}}
		l := &Listener{Source: db}
		sub, err := l.Resume("room", 0)
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		short, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := sub.Next(short); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		if _, err := sub.Next(t.Context()); !errors.Is(err, sentinel) {
			t.Fatal(err)
		}
		if m, err := sub.Next(t.Context()); err != nil || m.Position != 1 || db.calls != 4 {
			t.Fatal(m, err, db.calls)
		}
	})
}

type testLog interface {
	Reader
	batchReader
	BroadcastBatch(context.Context, []Broadcast) error
	Trim(context.Context, time.Time, int) (int64, error)
}

func TestNativeSharedPolling(t *testing.T) {

	testcases.RunEngines(t, postgresShared, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "poll.db")
		r := migrate.Runner{SQLitePath: path, Sources: []fs.FS{SQLiteMigrations()}}
		if err := r.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, db)
		exerciseShared(t, Log{DB: sqlite.Wrap(db)})
		if _, err := db.ExecContext(t.Context(), "INSERT INTO grail_cable_topics VALUES ('history', ?)", historyStart); err != nil {
			t.Fatal(err)
		}
		exerciseReplay(t, Log{DB: sqlite.Wrap(db)})
	})
}

// Model a trimmed topic with enough space for several pages and a final
// publish during replay. The last representable position must be usable.
const historyStart int64 = math.MaxInt64 - 1031

func exerciseReplay(t *testing.T, db testLog) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	publish := func(first, last int) {
		var batch []Broadcast
		for i := first; i <= last; i++ {
			batch = append(batch, Broadcast{"history", []byte(fmt.Sprint(i))}, Broadcast{"noise", nil})
		}
		if err := db.BroadcastBatch(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}
	publish(1, 1025)
	listener := &Listener{Source: db}
	sub, err := listener.Resume("history", historyStart)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	check := func(s *Subscription, i int) int64 {
		t.Helper()
		m, nextErr := s.Next(ctx)
		if nextErr != nil || m.Position != historyStart+int64(i) || string(m.Payload) != fmt.Sprint(i) {
			t.Fatalf("message %d: got %v, %v", i, m, nextErr)
		}
		return m.Position
	}
	var saved int64
	for i := 1; i <= 67; i++ {
		saved = check(sub, i)
	}
	check(sub, 68) // delivered, but the consumer crashed before saving
	sub.Close()
	replay, err := listener.Resume("history", saved)
	if err != nil {
		t.Fatal(err)
	}
	defer replay.Close()
	check(replay, 68)
	late, err := listener.Subscribe(ctx, "history")
	if err != nil {
		t.Fatal(err)
	}
	defer late.Close()
	publish(1026, 1031)
	for i := 1026; i <= 1031; i++ {
		check(late, i)
	}
	for i := 69; i <= 1031; i++ {
		check(replay, i)
	}
	if err := db.BroadcastBatch(ctx, []Broadcast{{"noise", nil}, {"history", nil}}); err == nil {
		t.Fatal("accepted overflow")
	}
	if head, err := db.Head(ctx, "noise"); err != nil || head != 1031 {
		t.Fatal("partial batch", head, err)
	}
}

func exerciseShared(t *testing.T, db testLog) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := db.BroadcastBatch(ctx, []Broadcast{{"trim", nil}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Trim(ctx, time.Now().Add(time.Hour), 1); err != nil {
		t.Fatal(err)
	}
	const name = "hello '🍵"
	l := &Listener{Source: db, BatchSize: 2, PollInterval: time.Millisecond * 10}
	sub, err := l.Subscribe(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if broadcastBatchErr := db.BroadcastBatch(ctx, []Broadcast{{name, []byte("1")}, {"other", []byte("x")}, {name, []byte("2")}, {name, []byte("3")}}); broadcastBatchErr != nil {
		t.Fatal(broadcastBatchErr)
	}
	cursors := []cursor{{name, 0}, {"idle", 0}, {"trim", 0}, {name, 2}, {"other", 0}, {name, math.MaxInt64}, {"trim", 1}}
	got, err := db.readMany(ctx, cursors, 2)
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range cursors {
		want, readErr := db.Read(ctx, c.topic, c.after, 2)
		if !errors.Is(got[i].err, readErr) || fmt.Sprint(got[i].messages) != fmt.Sprint(want) {
			t.Fatalf("%v got %v %v want %v %v", c, got[i].messages, got[i].err, want, readErr)
		}
	}
	// A late join starts at the committed head. A slow reader keeps its
	// own cursor and sees a gap if retention overtakes it.
	late, err := l.Subscribe(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	defer late.Close()
	slow, err := l.Resume(name, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer slow.Close()
	for i := 1; i <= 3; i++ {
		m, err := sub.Next(ctx)
		if err != nil || m.Position != int64(i) {
			t.Fatal(m, err)
		}
	}
	if _, err := db.Trim(ctx, time.Now().Add(time.Hour), 10); err != nil {
		t.Fatal(err)
	}
	if _, err := slow.Next(ctx); !errors.Is(err, ErrGap) {
		t.Fatal(err)
	}
	if err := db.BroadcastBatch(ctx, []Broadcast{{name, []byte("4")}}); err != nil {
		t.Fatal(err)
	}
	if m, err := late.Next(ctx); err != nil || m.Position != 4 {
		t.Fatal(m, err)
	}
}

type batchProbe chan int

func (p batchProbe) readMany(_ context.Context, cursors []cursor, _ int) ([]readResult, error) {
	p <- len(cursors)
	return make([]readResult, len(cursors)), nil
}

func TestSharedIdleQueries(t *testing.T) {
	t.Run("SQLite", checkIdleSQLite)
	t.Run("concurrent SQL wakeup", checkSQLiteWakeDuringSweep)
	synctest.Test(t, func(t *testing.T) {
		probe := make(batchProbe, 200)
		db := &pollReader{read: func(context.Context, int) ([]Message, error) { probe <- 1; return nil, nil }}
		l := &Listener{Source: db, PollInterval: time.Second}

		l.init()
		l.db = probe
		var subs []*Subscription
		for i := range 100 {
			sub, err := l.Resume(fmt.Sprint(i), 0)
			if err != nil {
				t.Fatal(err)
			}
			subs = append(subs, sub)
			go func() {
				if _, err := sub.Next(t.Context()); !errors.Is(err, io.EOF) {
					t.Error(err)
				}
			}()
		}
		synctest.Wait()
		for len(probe) > 0 {
			<-probe
		}
		time.Sleep(time.Second)
		synctest.Wait()
		var queries []int
		for len(probe) > 0 {
			queries = append(queries, <-probe)
		}
		if fmt.Sprint(queries) != "[64 36]" {
			t.Errorf("poll queries %v", queries)
		}
		for _, s := range subs {
			s.Close()
		}
		synctest.Wait()
		if l.running || len(l.waiting) != 0 || len(l.ready) != 0 {
			t.Error("idle listener still active")
		}
	})
}

func TestSharedSlowSweep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const interval = 100 * time.Millisecond
		var starts []time.Duration
		start := time.Now()
		db := &pollReader{read: func(_ context.Context, n int) ([]Message, error) {
			starts = append(starts, time.Since(start))
			if n == 4 {
				return []Message{{Position: 1}}, nil
			}
			time.Sleep(3 * interval)
			return nil, nil
		}}
		l := &Listener{Source: db, PollInterval: interval}
		sub, err := l.Resume("quiet", 0)
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		if _, err := sub.Next(t.Context()); err != nil {
			t.Fatal(err)
		}
		for i, at := range starts {
			if want := time.Duration(i) * 4 * interval; at != want {
				t.Fatalf("poll %d started at %v, want %v", i, at, want)
			}
		}
	})
}

type pollTrace struct {
	Reader
	topics chan string
}

func (p pollTrace) Read(_ context.Context, topic string, _ int64, _ int) ([]Message, error) {
	p.topics <- topic
	return nil, nil
}

func TestSharedWakeKeepsFallbackDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var hub Hub
		db := pollTrace{topics: make(chan string, 10)}
		l := &Listener{Source: db, Hub: &hub, PollInterval: time.Second}
		for _, topic := range []string{"busy", "quiet"} {
			sub, err := l.Resume(topic, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer sub.Close()
			go func() {
				if _, err := sub.Next(t.Context()); !errors.Is(err, io.EOF) {
					t.Error(err)
				}
			}()
		}
		checkReads := func(busy, quiet int) {
			t.Helper()
			synctest.Wait()
			got := map[string]int{}
			for len(db.topics) > 0 {
				got[<-db.topics]++
			}
			if got["busy"] != busy || got["quiet"] != quiet {
				t.Fatalf("reads %v, want busy=%d quiet=%d", got, busy, quiet)
			}
		}
		checkReads(1, 1)
		for range 3 {
			time.Sleep(250 * time.Millisecond)
			hub.Signal("busy")
			checkReads(1, 0)
		}
		time.Sleep(250 * time.Millisecond)
		checkReads(1, 1)
	})
}

// Isolate the work added by notifications on top of the retained log.
// Each Next consumes one complete page and registers the following cursor.
func BenchmarkSharedDelivery(b *testing.B) {
	for _, notify := range []bool{false, true} {
		b.Run(fmt.Sprintf("hub=%t", notify), func(b *testing.B) {
			db := &pollReader{read: func(_ context.Context, n int) ([]Message, error) {
				return []Message{{int64(n), []byte("payload")}}, nil
			}}
			stream := &Listener{Source: db, BatchSize: 1}
			if notify {
				stream.Hub = &Hub{}
			}
			sub, err := stream.Resume("room", 0)
			if err != nil {
				b.Fatal(err)
			}
			defer sub.Close()
			b.ReportAllocs()
			for b.Loop() {
				if _, err := sub.Next(b.Context()); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// Pause fan-out between taking the Hub snapshot and notifying the
// listener. A direct subscriber gives us a barrier inside that snapshot.
func TestSharedLateNotification(t *testing.T) {
	var h Hub
	ch, stop := h.Subscribe("room")
	defer stop()
	l := &Listener{Hub: &h}
	l.init()
	c := cursor{"room", 3}
	old := &poll{cursor: c, listener: l, done: make(chan struct{})}
	next := &poll{cursor: c, listener: l, done: make(chan struct{})}
	l.mu.Lock()
	l.waiting[c] = old
	h.add(hubTarget{poll: old}, c.topic)
	done := make(chan struct{})
	go func() {
		h.Signal(c.topic)
		close(done)
	}()
	<-ch
	// Both paths now need the other's lock if signal holds Hub.mu.
	l.remove(old)
	l.waiting[c] = next
	h.add(hubTarget{poll: next}, c.topic)
	l.mu.Unlock()
	<-done
	if len(l.ready) != 0 || len(l.wake) != 0 {
		t.Fatal("retired poll scheduled another read")
	}
	h.Signal(c.topic)
	if _, ok := l.ready[next]; !ok || len(l.wake) != 1 {
		t.Fatal("replacement poll lost its notification")
	}
	l.remove(next)
}
