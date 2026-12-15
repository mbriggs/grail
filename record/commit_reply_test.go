package record_test

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"grail/internal/testdb"
	"grail/record"
)

type replyConn struct {
	net.Conn
	drop *atomic.Bool
}

func (c *replyConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 && c.drop.Swap(false) {
		return 0, io.ErrUnexpectedEOF
	}
	return n, err
}

// Arm the connection after RELEASE. The next read receives a real server
// reply, which we can withhold from pgx after the outcome is durable.
func TestTransactionReply(t *testing.T) {
	for _, outcome := range []string{"commit", "constraint", "cancel"} {
		for _, lose := range []bool{false, true} {
			name := outcome
			if lose {
				name += "/lost"
			} else {
				name += "/received"
			}
			t.Run(name, func(t *testing.T) {
				testTransactionReply(t, outcome, lose)
			})
		}
	}
}

func testTransactionReply(t *testing.T, outcome string, lose bool) {
	db := testdb.Postgres(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, err := db.Exec(ctx, "CREATE TABLE items(id int UNIQUE DEFERRABLE INITIALLY DEFERRED)"); err != nil {
		t.Fatal(err)
	}
	cfg := db.Config().ConnConfig
	dial := cfg.DialFunc
	var drop atomic.Bool
	cfg.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &replyConn{Conn: conn, drop: &drop}, nil
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(t.Context())
	var calls []string
	err = record.TransactionFunc(ctx, conn, func(tx pgx.Tx) error {
		if err := record.TransactionFunc(ctx, tx, func(sp pgx.Tx) error {
			if err := record.AfterCommit(sp, func() { calls = append(calls, "commit") }); err != nil {
				return err
			}
			if err := record.AfterRollback(sp, func() { calls = append(calls, "rollback") }); err != nil {
				return err
			}
			if _, err := sp.Exec(ctx, "INSERT INTO items VALUES(1)"); err != nil {
				return err
			}
			if outcome == "constraint" {
				_, err := sp.Exec(ctx, "INSERT INTO items VALUES(1)")
				return err
			}
			return nil
		}); err != nil {
			return err
		}
		if len(calls) != 0 {
			t.Fatal("early callback")
		}
		drop.Store(lose)
		if outcome == "cancel" {
			cancel()
		}
		return nil
	})
	var server *pgconn.PgError
	want := []string{"rollback"}
	switch {
	case lose:
		want = nil
		if err == nil || drop.Load() || !conn.IsClosed() {
			t.Fatalf("lost reply: err=%v armed=%v closed=%v", err, drop.Load(), conn.IsClosed())
		}
	case outcome == "commit":
		want = []string{"commit"}
		if err != nil {
			t.Fatal(err)
		}
	case outcome == "cancel":
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	default:
		if !errors.As(err, &server) || server.Code != "23505" {
			t.Fatal(err)
		}
	}
	if !slices.Equal(calls, want) {
		t.Fatalf("callbacks %v, want %v", calls, want)
	}
	var rows int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM items").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if outcome == "commit" && rows != 1 || outcome != "commit" && rows != 0 {
		t.Fatal(rows)
	}
}
