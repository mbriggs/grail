package job

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func (h Handler) sqlitePoll(db *sql.DB) Poll {
	return func(ctx context.Context) (bool, error) {
		if observer(ctx) == nil {
			return h.sqlite.poll(ctx, db)
		}
		start := time.Now()
		worker := h.sqlite
		worker.Promote = sqlitePromoter(ctx)
		worked, err := worker.poll(ctx, db)
		if !worked && err != nil {
			sqliteClaimError(ctx, h.sqlite.Queue, start, err)
		}
		return worked, err
	}
}

// Select builds a worker poller. An empty list or "*" selects global
// priority across registered queues. Otherwise queue order wins, with
// trailing stars expanded in lexical order. Each pattern must match.
func sqliteSelect(handle record.DB, patterns []string, handlers ...Handler) (Poll, error) {
	db, poolErr := sqlite.UnwrapPool(handle)
	if poolErr != nil {
		return nil, poolErr
	}
	names := make([]string, 0, len(handlers))
	byName := make(map[string]Handler, len(handlers))
	for _, h := range handlers {
		if h.err != nil {
			return nil, h.err
		}
		if h.sqliteErr != nil {
			return nil, h.sqliteErr
		}
		if h.sqlite.Run == nil {
			return nil, errSQLiteSchedule
		}
		names = append(names, h.sqlite.Queue)
		byName[h.sqlite.Queue] = h
	}
	names, global, err := jobrun.SelectQueues(patterns, names)
	if err != nil {
		return nil, err
	}
	if len(names) == 1 {
		return byName[names[0]].sqlitePoll(db), nil
	}
	selection, err := sqliteNewSelector(names, global)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (bool, error) {
		polled := time.Now()
		c, err := selection.take(ctx, db, sqlitePromoter(ctx))
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			sqliteClaimError(ctx, "", polled, err)
			return false, err
		}
		return true, byName[c.Queue].sqlite.Run(ctx, db, c, polled)
	}, nil
}
