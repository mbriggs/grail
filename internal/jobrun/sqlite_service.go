package jobrun

import (
	"context"
	"database/sql"
	"errors"
)

// SQLiteService connects a SQLite scheduler or dispatcher to Supervisor.
// Applications normally use Process on sqlitejob.Scheduler or sqlitejob.Dispatcher.
// Sync runs inside the startup transaction. Return an error to cancel
// registration and leave commit or rollback to the supervisor. Loop runs on
// every start, including replacements. A nil Dispatcher selects scheduling.
type SQLiteService struct {
	Sync       func(context.Context, *sql.Tx) error
	Dispatcher *DispatcherStatus
	Loop       func(context.Context, *sql.DB) error
	Validate   func() error
}

func (s SQLiteService) Kind() string {
	if s.Dispatcher != nil {
		return "dispatcher"
	}
	return "scheduler"
}

func (s SQLiteService) Check() error {
	if s.Sync != nil && s.Dispatcher != nil || s.Loop == nil {
		return errors.New("job: invalid SQLite service")
	}
	if s.Validate != nil {
		return s.Validate()
	}
	return nil
}

// Run starts a standalone service after synchronizing tasks.
func (s SQLiteService) Run(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return errors.New("job: missing SQLite database")
	}
	if err := s.Check(); err != nil {
		return err
	}
	if err := s.SyncTasks(ctx, db); err != nil {
		return err
	}
	return s.Loop(ctx, db)
}

func (s SQLiteService) SyncTasks(ctx context.Context, db *sql.DB) error {
	if s.Sync == nil {
		return nil
	}
	return SQLiteStartup(ctx, db, s.Sync)
}
