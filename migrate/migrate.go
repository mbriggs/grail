package migrate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"slices"
	"time"
)

// Runner uses a PostgreSQL URL or a SQLite file. SQLitePath requires a
// database/sql driver registered as "sqlite", such as modernc.org/sqlite. Sources are walked recursively.
// Scope limits changes to files named VERSION_name.scope.sql.
type Runner struct {
	// Logger records committed migrations at debug level. Defaults to slog.Default().
	Logger *slog.Logger
	// Progress selects plain command output in place of structured logging.
	// A failed write stops the run and identifies the step already committed.
	// Use io.Discard to suppress progress.
	Progress io.Writer
	// Connect opens a dedicated session for URL. Use migrate/pg.Connect.
	Connect     func(context.Context, string) (Session, error)
	URL         string
	SQLitePath  string
	Scope       string
	Environment string
	Sources     []fs.FS
}

var ErrLocked = errors.New("another migration is running")
var ErrPending = errors.New("pending migrations")

// Migrate applies every pending file in ascending version order.
func (r Runner) Migrate(ctx context.Context) error { return r.run(ctx, request{action: latest}) }

// To chooses one direction, like Rails MigrationContext.Migrate. Moving
// down leaves gaps at or below v pending. Moving up (including to the
// current version) fills gaps through v. Zero rolls back all versions.
func (r Runner) To(ctx context.Context, v Version) error {
	return r.run(ctx, request{action: target, version: v})
}

// Up applies only v if pending.
func (r Runner) Up(ctx context.Context, v Version) error {
	return r.run(ctx, request{action: up, version: v})
}

// Down reverts only v if applied.
func (r Runner) Down(ctx context.Context, v Version) error {
	return r.run(ctx, request{action: down, version: v})
}

// Forward applies up to n pending migrations, oldest first.
func (r Runner) Forward(ctx context.Context, n int) error {
	return r.run(ctx, request{action: forward, steps: n})
}

// Rollback reverts up to n applied migrations, newest first.
func (r Runner) Rollback(ctx context.Context, n int) error {
	return r.run(ctx, request{action: rollback, steps: n})
}

// Redo rolls back n migrations and then applies all pending files.
func (r Runner) Redo(ctx context.Context, n int) error {
	return r.run(ctx, request{action: redo, steps: n})
}

// RedoVersion reverts v if applied and runs its up script.
func (r Runner) RedoVersion(ctx context.Context, v Version) error {
	return r.run(ctx, request{action: redoOne, version: v})
}

// Check returns an error wrapping ErrPending with the pending paths.
func (r Runner) Check(ctx context.Context) error {
	return checkPending(r.Status(ctx))
}

func checkPending(files []Status, err error) error {
	if err != nil {
		return err
	}
	var pending []string
	for _, f := range files {
		if !f.Applied {
			pending = append(pending, f.Path)
		}
	}
	if len(pending) > 0 {
		return fmt.Errorf("%w: %v; run grail db:migrate", ErrPending, pending)
	}
	return nil
}

func (r Runner) merge(files []Status, versions map[Version]bool) []Status {
	for i, f := range files {
		files[i].Applied = versions[f.Version]
		delete(versions, f.Version)
	}
	for v := range versions {
		files = append(files, Status{Version: v, Applied: true})
	}
	slices.SortFunc(files, byVersion)
	if r.Scope != "" {
		files = slices.DeleteFunc(files, func(f Status) bool { return f.Scope != r.Scope })
	}
	return files
}

func checkApplication(embedded fs.FS, versions map[Version]bool) error {
	files, err := discover([]fs.FS{embedded})
	if err != nil {
		return err
	}
	return checkPending((Runner{}).merge(files, maps.Clone(versions)), nil)
}

// Version zero denotes an empty database. PostgreSQL stores versions as
// text, so its primary key alone cannot rule out numeric aliases like 1 and 01.
func recordedVersions(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
}) (map[Version]bool, error) {
	versions := map[Version]bool{}
	for rows.Next() {
		var v Version
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		if v <= 0 || versions[v] {
			return nil, fmt.Errorf("invalid or duplicate recorded migration %d", v)
		}
		versions[v] = true
	}
	return versions, rows.Err()
}

func (r Runner) logChange(ctx context.Context, direction, path string, start time.Time) error {
	elapsed := time.Since(start).Round(time.Microsecond)
	log := r.Progress
	if log == nil {
		logger := r.Logger
		if logger == nil {
			logger = slog.Default()
		}
		logger.DebugContext(ctx, "migration committed", "direction", direction, "path", path, "elapsed", elapsed)
		return nil
	}
	line := fmt.Sprintf("%s %s (%s)\n", direction, path, elapsed)
	n, err := io.WriteString(log, line)
	if err == nil && n != len(line) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return fmt.Errorf("%s %s committed but progress log failed: %w", direction, path, err)
	}
	return nil
}
