package accounts

import (
	"context"
	"database/sql"

	"github.com/mbriggs/grail/record/sqlite"
)

func RecentSearches(ctx context.Context, db sqlite.DB, user int64) ([]Search, error) {
	return Searches.Where(Searches.UserID.Eq(user)).Order(Searches.ID.Desc()).All(ctx, db)
}

// History has no external references. Replacing an entry moves it to the
// front even for simultaneous submissions. Check status in the same write
// so a request racing deactivation cannot recreate the user's history.
func RecordSearch(ctx context.Context, db sqlite.Execer, user int64, query string) error {
	n, err := insertSearch(ctx, db, query, user)
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}

func ClearSearches(ctx context.Context, db sqlite.Execer, user int64) error {
	_, err := Searches.Where(Searches.UserID.Eq(user)).DeleteAll(ctx, db)
	return err
}
