package accounts

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

// SQLite has stepped the first statement but the caller hasn't scanned
// its row yet. Commit on the other pool before any owner lookup can run.
type sessionHandoff struct {
	*sql.DB
	writer    *sql.DB
	committed bool
}

func (s *sessionHandoff) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil || s.committed {
		return rows, err
	}
	_, err = s.writer.ExecContext(ctx, `BEGIN IMMEDIATE;
 DELETE FROM sessions WHERE user_id=1;
 UPDATE users SET name='After',role='administrator',status='active' WHERE id=1;
 COMMIT`)
	if err != nil {
		//nolint:sqlclosecheck // On success the caller owns rows. Close only on handoff failure.
		return nil, errors.Join(err, rows.Close())
	}
	s.committed = true
	return rows, nil
}

func TestSessionHandoff(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"active", "banned", "deactivated"} {
		t.Run(status, func(t *testing.T) {
			ctx := t.Context()
			db, token := presenceDB(t)
			if _, err := db.ExecContext(t.Context(), "UPDATE users SET role='member',status=? WHERE id=1", status); err != nil {
				t.Fatal(err)
			}
			reader, count := testdb.SQLiteQueries(t, db)
			readerRecords := sqlite.Wrap(reader)
			handoff := &sessionHandoff{DB: reader, writer: db}
			viewer, err := currentViewer(ctx, sqlite.Wrap(handoff), token, time.Now())
			if n := count(); !handoff.committed || n != 1 {
				t.Errorf("committed=%t, viewer took %d statements, err=%v", handoff.committed, n, err)
			}
			if status == "active" {
				if err != nil || viewer.UserID != 1 || viewer.Administrator || viewer.ViewerName != "Ada" {
					t.Fatal("session inherited the later identity", viewer, err)
				}
				settings, accountSettingsErr := viewer.AccountSettings(ctx, readerRecords)
				if accountSettingsErr != nil || settings.Admin {
					t.Fatal("promotion escaped into account settings", accountSettingsErr)
				}
			} else if !errors.Is(err, ErrUnauthorized) || viewer != (Viewer{}) {
				t.Fatal("session and active user never overlapped", viewer, err)
			}
			if _, err := Resume(ctx, readerRecords, token); !errors.Is(err, ErrUnauthorized) {
				t.Fatal("revoked session survived handoff", err)
			}
		})
	}
}
