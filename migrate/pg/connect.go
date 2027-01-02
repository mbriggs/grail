// Package pg supplies dedicated PostgreSQL sessions to migrate.Runner.
package pg

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/pgzone"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

// Connect parses a pool URL but borrows no connections from the application.
// The session uses UTC unless the URL names a zone. Each migration runner holds its session until it releases the advisory lock.
func Connect(ctx context.Context, url string) (migrate.Session, error) {
	if url == "" {
		return nil, errors.New("missing database URL")
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	pgzone.UTC(cfg.ConnConfig.RuntimeParams)
	conn, err := pgx.ConnectConfig(ctx, cfg.ConnConfig)
	if err != nil {
		return nil, err
	}
	return session{DB: pg.Wrap(conn), conn: conn}, nil
}

type session struct {
	record.DB
	conn *pgx.Conn
}

func (s session) Database() string                { return s.conn.Config().Database }
func (s session) Close(ctx context.Context) error { return s.conn.Close(ctx) }
func (s session) Idle() bool                      { return s.conn.PgConn().TxStatus() == 'I' }

// scriptError finds the line, since PostgreSQL counts characters from the start.
func scriptError(body string, err error) error {
	refused, ok := errors.AsType[*pgconn.PgError](err)
	if !ok {
		return err
	}
	line := 0
	if refused.Position > 0 {
		line = 1
		for i, r := range []rune(body) {
			if i+1 >= int(refused.Position) {
				break
			}
			if r == '\n' {
				line++
			}
		}
	}
	return &migrate.ScriptError{Err: err, Detail: refused.Detail, Line: line}
}

// PostgreSQL reports a blank command tag for comment-only scripts. Check
// transaction ownership before allowing the runner to write migration history.
func (s session) Script(ctx context.Context, body string, outside bool, finish func(record.DB, bool) error) error {
	if outside {
		if finish == nil {
			return errors.New("migration outside a transaction requires a version callback")
		}
		tag, err := s.conn.Exec(ctx, body)
		if err != nil {
			return scriptError(body, err)
		}
		if !s.Idle() {
			return errors.New("migration left a transaction open")
		}
		return finish(s.DB, tag.String() == "")
	}
	return pgx.BeginFunc(ctx, s.conn, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, body)
		if err != nil {
			return scriptError(body, err)
		}
		if s.conn.PgConn().TxStatus() != 'T' {
			if finish == nil {
				return errors.New("seed escaped its transaction")
			}
			return errors.New("migration ended the runner transaction; inspect schema before retry")
		}
		if finish == nil {
			return nil
		}
		return finish(pg.WrapTx(tx), tag.String() == "")
	})
}
