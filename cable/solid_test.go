//go:build !grail_sqlite

package cable_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

type gatedBatch struct {
	cable.Postgres
	entered, release chan struct{}
	sizes            []int
}

func (g *gatedBatch) BroadcastBatch(ctx context.Context, batch []cable.Broadcast) error {
	g.sizes = append(g.sizes, len(batch))
	if len(g.sizes) == 2 {
		close(g.entered)
		select {
		case <-g.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return g.Postgres.BroadcastBatch(ctx, batch)
}

func TestSolidCableDrain(t *testing.T) {
	solid := testcases.Reference(t, "GRAIL_SOLID_CABLE_ROOT")
	rails := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	db := testdb.Postgres(t, cable.Migrations())
	cmd := testcases.Ruby(ctx, "-I"+filepath.Join(solid, "lib"), "-I"+filepath.Join(solid, "app/models"),
		"-I"+filepath.Join(rails, "activesupport/lib"), "-I"+filepath.Join(rails, "activemodel/lib"),
		"-I"+filepath.Join(rails, "activerecord/lib"), "-I"+filepath.Join(rails, "actioncable/lib"),
		"testdata/solid_cable.rb")
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+db.Config().ConnString())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Solid Cable: %v %s", err, out)
	}
	const want = `[[2,2,1],["A","B"],["A","B","C","E"],["A","B","C","E"],["D"]]`
	if strings.TrimSpace(string(out)) != want {
		t.Fatalf("Solid Cable: %s", out)
	}
	store := &gatedBatch{Postgres: cable.Postgres{DB: pg.Wrap(db)}, entered: make(chan struct{}), release: make(chan struct{})}
	l := (cable.Stream{Source: store.Postgres, BatchSize: 2}).Shared()
	for _, topic := range []string{"room", "other"} {
		_, broadcastErr := store.Broadcast(ctx, topic, []byte("old"))
		check(t, broadcastErr)
	}
	subscribe := func(topic string) *cable.Subscription {
		sub, subscribeErr := l.Subscribe(ctx, topic)
		check(t, subscribeErr)
		t.Cleanup(sub.Close)
		return sub
	}
	fast, slow := subscribe("room"), subscribe("room")
	w, err := cable.NewWriter(store, cable.WriterOptions{BatchSize: 2, Delay: time.Hour})
	check(t, err)
	release := sync.OnceFunc(func() { close(store.release) })
	defer testcases.CloseContext(t, w)
	defer release()
	for _, s := range []string{"A", "B", "C"} {
		check(t, w.Enqueue("room", []byte(s)))
	}
	check(t, w.Enqueue("other", []byte("D")))
	select {
	case <-store.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	read := func(sub *cable.Subscription, n int) []string {
		var values []string
		for range n {
			msg, nextErr := sub.Next(ctx)
			check(t, nextErr)
			values = append(values, string(msg.Payload))
		}
		return values
	}
	first := read(fast, 2)
	late := subscribe("other")
	check(t, w.Enqueue("room", []byte("E")))
	stop, done := context.WithCancel(ctx)
	done()
	if !errors.Is(w.Close(stop), context.Canceled) || !errors.Is(w.Enqueue("room", []byte("late")), cable.ErrStopped) {
		t.Fatal("writer did not stop accepting immediately")
	}
	release()
	check(t, w.Close(ctx))
	// Check exact committed counts before reading. A missing tail must
	// fail immediately, and extra rows cannot hide beyond the expected reads.
	for topic, wantHead := range map[string]int64{"room": 5, "other": 2} {
		head, headErr := store.Head(ctx, topic)
		check(t, headErr)
		if head != wantHead {
			t.Fatalf("%s head %d, want %d", topic, head, wantHead)
		}
	}
	got, err := json.Marshal([]any{store.sizes, first, slices.Concat(first, read(fast, 2)), read(slow, 4), read(late, 1)})
	check(t, err)
	if string(got) != want {
		t.Fatalf("Grail: %s", got)
	}
}
