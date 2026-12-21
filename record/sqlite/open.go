package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/sqlitefile"
)

// OpenPool opens an existing SQLite file with foreign keys, immediate transactions
// and a five-second busy timeout. Register modernc.org/sqlite in the app.
// One application connection is available by default. SetMaxOpenConns can
// raise this limit for concurrent readers.
// SQLite runs automatic WAL checkpoints on the writer.
func OpenPool(ctx context.Context, path string) (*sql.DB, error) {
	return openPool(ctx, path, false)
}

// OpenWithBackgroundCheckpoints opens the same pool as OpenPool but moves
// checkpoint work to a separate connection. Allow space for a larger WAL
// during sustained writes. Close the pool to stop and join the checkpointer.
func OpenWithBackgroundCheckpoints(ctx context.Context, path string) (*sql.DB, error) {
	return openPool(ctx, path, true)
}

func openPool(ctx context.Context, path string, background bool) (_ *sql.DB, failure error) {
	dsn, err := sqlitefile.ApplicationDSN(path, background)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// Once the checkpointer starts, closing the application pool also
	// stops the worker and closes its maintenance connection.
	defer func() {
		if failure != nil {
			errtree.Append(&failure, db.Close())
		}
	}()
	db.SetMaxOpenConns(1)
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		return nil, err
	}
	if mode != "wal" {
		return nil, errors.New("sqlite: WAL unavailable")
	}
	if !background {
		return db, nil
	}
	c := &walConnector{dsn: dsn, maintenance: db, stop: make(chan struct{}), done: make(chan struct{})}
	db = sql.OpenDB(c)
	db.SetMaxOpenConns(1)
	go c.run()
	if err := db.PingContext(ctx); err != nil {
		return nil, err
	}
	return db, nil
}

// database/sql closes the connector with the pool. The checkpointer never
// waits for an application connection, even with MaxOpenConns set to one.
type walConnector struct {
	maintenance *sql.DB
	stop, done  chan struct{}
	dsn         string
}

func (c *walConnector) Driver() driver.Driver { return c.maintenance.Driver() }

func (c *walConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.Driver().Open(c.dsn)
}

func (c *walConnector) Close() error {
	close(c.stop)
	<-c.done
	return errors.Join(c.checkpoint(), c.maintenance.Close())
}

func (c *walConnector) run() {
	defer close(c.done)
	checkpointLoop(c.stop, c.checkpoint)
}

// SQLite arbitrates between processes. PASSIVE can leave work for another
// tick if a reader pins older pages or another checkpointer holds the lock.
func (c *walConnector) checkpoint() error {
	var busy, logPages, checkpointed int
	err := c.maintenance.QueryRowContext(context.Background(), "PRAGMA main.wal_checkpoint(PASSIVE)").Scan(&busy, &logPages, &checkpointed)
	if err == nil && busy != 0 {
		return fmt.Errorf("sqlite: WAL checkpoint busy (%d of %d pages checkpointed)", checkpointed, logPages)
	}
	return err
}

func checkpointLoop(stop <-chan struct{}, checkpoint func() error) {
	const interval = 250 * time.Millisecond
	delay := interval
	timer := time.NewTimer(delay)
	defer timer.Stop()
	//grail:loop daemon
	for {
		select {
		case <-stop:
			return
		case <-timer.C:
		}
		if err := checkpoint(); err != nil {
			delay = min(delay*2, 30*time.Second)
			slog.Warn("SQLite WAL checkpoint failed", "retry_in", delay, "err", err)
		} else {
			delay = interval
		}
		timer.Reset(delay)
	}
}
