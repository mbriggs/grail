//go:build !grail_sqlite

package cable

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

type fanoutPool struct {
	*pgxpool.Pool
	reads   atomic.Int64
	cursors atomic.Int64
}

func (p *fanoutPool) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	p.reads.Add(1)
	n := 1
	if topics, ok := args[0].([]string); ok {
		n = len(topics)
	}
	p.cursors.Add(int64(n))
	return p.Pool.Query(ctx, sql, args...)
}

func fanoutHistory(t testing.TB) (*fanoutPool, *Listener) {
	t.Helper()
	pool := &fanoutPool{Pool: testdb.Postgres(t, Migrations())}
	log := Postgres{DB: pg.Wrap(pool)}
	batch := make([]Broadcast, 96)
	for i := range batch {
		data := make([]byte, 1024)
		data[0] = byte(i + 1)
		batch[i] = Broadcast{Topic: "room", Payload: data}
	}
	if err := log.BroadcastBatch(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
	return pool, (Stream{Source: log, BatchSize: 8}).Shared()
}

// Each reader consumes the same number of messages. Hold lagging readers
// after one delivery until every fast reader has crossed a batch boundary.
func fanoutRound(t testing.TB, l *Listener, lagging int) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	start, release := make(chan struct{}), make(chan struct{})
	advance := make(chan struct{})
	done := make(chan error, 32)
	for i := range 32 {
		after := 64
		if i < lagging {
			after -= 8 * (i + 1)
		}
		sub, err := l.Resume("room", int64(after))
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			defer sub.Close()
			<-start
			for j := 1; j <= 16; j++ {
				msg, err := sub.Next(ctx)
				if err != nil {
					done <- err
					return
				}
				if msg.Position != int64(after+j) || len(msg.Payload) != 1024 || int(msg.Payload[0]) != after+j {
					done <- fmt.Errorf("reader %d at %d, expected %d", i, msg.Position, after+j)
					return
				}
				msg.Payload[0] = 0
				if j == 1 {
					done <- nil
					gate := advance
					if i < lagging {
						gate = release
					}
					select {
					case <-gate:
					case <-ctx.Done():
						return
					}
				}
			}
			done <- nil
		}()
	}
	close(start)
	for range 32 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	close(advance)
	for range 32 - lagging {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	close(release)
	for range lagging {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestSharedLaggingReaders(t *testing.T) {
	_, listener := fanoutHistory(t)
	fanoutRound(t, listener, 8)
}

func BenchmarkSharedFanout(b *testing.B) {
	pool, listener := fanoutHistory(b)
	for _, lagging := range []int{0, 8} {
		b.Run(fmt.Sprintf("lagging=%d", lagging), func(b *testing.B) {
			pool.reads.Store(0)
			pool.cursors.Store(0)
			b.ReportAllocs()
			for b.Loop() {
				fanoutRound(b, listener, lagging)
			}
			b.ReportMetric(float64(pool.reads.Load())/float64(b.N), "queries/op")
			b.ReportMetric(float64(pool.cursors.Load())/float64(b.N), "cursors/op")
		})
	}
}
