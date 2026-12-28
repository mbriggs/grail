package pg

import (
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrPoolBusy means that ClosePool gave up on connections that were still in use.
var ErrPoolBusy = errors.New("record: connections are still in use")

// ClosePool closes the pool for a process that is about to exit. The pool's own Close waits
// for every borrowed connection, which takes minutes when the database doesn't answer.
// After wait, ClosePool returns ErrPoolBusy and leaves the rest to the exit.
func ClosePool(pool *pgxpool.Pool, wait time.Duration) error {
	if pool == nil {
		return nil
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		pool.Close()
	}()
	select {
	case <-closed:
		return nil
	case <-time.After(wait):
		return ErrPoolBusy
	}
}
