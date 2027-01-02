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

// Option controls SQLite pool configuration.
type Option uint8

// BackgroundCheckpoints moves WAL checkpoint work to a separate connection.
// Allow space for a larger WAL during sustained writes. Close the pool to
// stop the worker and perform a final passive checkpoint, unless another process
// is already doing one.
const BackgroundCheckpoints Option = 1

// OpenPool opens an existing SQLite file with foreign keys, immediate transactions
// and a five-second busy timeout. Register modernc.org/sqlite in the app.
// One application connection is available by default. SetMaxOpenConns can
// raise this limit for concurrent readers.
// By default SQLite runs automatic WAL checkpoints on the writer.
func OpenPool(ctx context.Context, path string, options ...Option) (_ *sql.DB, failure error) {
	background := false
	for _, option := range options {
		if option != BackgroundCheckpoints {
			return nil, fmt.Errorf("sqlite: unknown option %d", option)
		}
		background = true
	}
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
	// The worker outlives the startup context. Closing the connector cancels
	// active maintenance before waiting for the worker to release its connection.
	worker, cancel := context.WithCancel(context.WithoutCancel(ctx))
	c := &walConnector{dsn: dsn, maintenance: db, cancel: cancel, done: make(chan struct{})}
	db = sql.OpenDB(c)
	db.SetMaxOpenConns(1)
	go c.run(worker)
	if err := db.PingContext(ctx); err != nil {
		return nil, err
	}
	return db, nil
}

// database/sql closes the connector with the pool. The checkpointer never
// waits for an application connection, even with MaxOpenConns set to one.
type walConnector struct {
	maintenance *sql.DB
	done        chan struct{}
	cancel      context.CancelFunc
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
	c.cancel()
	<-c.done
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := c.checkpoint(ctx)
	if errors.Is(err, errCheckpointBusy) {
		err = nil // Another process is moving the log. Everything in it is saved either way.
	}
	return errors.Join(err, c.maintenance.Close())
}

func (c *walConnector) run(ctx context.Context) {
	defer close(c.done)
	checkpointLoop(ctx.Done(), func() error { return c.checkpoint(ctx) })
}

var errCheckpointBusy = errors.New("sqlite: WAL checkpoint busy")

// SQLite arbitrates between processes. PASSIVE can leave work for another
// tick if a reader pins older pages or another checkpointer holds the lock.
func (c *walConnector) checkpoint(ctx context.Context) error {
	var busy, logPages, checkpointed int
	err := c.maintenance.QueryRowContext(ctx, "PRAGMA main.wal_checkpoint(PASSIVE)").Scan(&busy, &logPages, &checkpointed)
	if err == nil && busy != 0 {
		if logPages < 0 {
			return fmt.Errorf("%w: another one is running", errCheckpointBusy)
		}
		return fmt.Errorf("%w (%d of %d pages checkpointed)", errCheckpointBusy, checkpointed, logPages)
	}
	return err
}

func checkpointLoop(stop <-chan struct{}, checkpoint func() error) {
	const interval, longest = 250 * time.Millisecond, 30 * time.Second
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
			select {
			case <-stop:
				return
			default:
			}
			delay = min(delay*2, longest)
			// Several processes share a file, so one often finds another at work.
			if !errors.Is(err, errCheckpointBusy) || delay == longest {
				slog.Warn("SQLite WAL checkpoint failed", "retry_in", delay, "err", err)
			}
		} else {
			delay = interval
		}
		timer.Reset(delay)
	}
}
