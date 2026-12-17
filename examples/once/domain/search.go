package domain

import (
	"context"
	"database/sql"
	"strings"
	"unicode"

	"github.com/mbriggs/grail/record/sqlite"
)

// Once replaces each non-word character with a space, including punctuation
// between words. Keep the spelling and spacing for recent searches.
func SearchQuery(raw string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsNumber(r) || unicode.Is(unicode.Pc, r) {
			return r
		}
		return ' '
	}, raw)
}

func RecentSearches(ctx context.Context, db sqlite.DB, user int64) ([]Search, error) {
	return Searches.Where(Searches.UserID.Eq(user)).Order(Searches.ID.Desc()).All(ctx, db)
}

// History has no external references. Replacing an entry moves it to the
// front even for simultaneous submissions. Check status in the same write
// so a request racing deactivation cannot recreate the user's history.
func RecordSearch(ctx context.Context, db sqlite.Execer, user int64, query string) error {
	if strings.TrimSpace(query) == "" {
		return nil
	}
	result, err := db.ExecContext(ctx, `INSERT OR REPLACE INTO searches(user_id,query)
 SELECT id,? FROM users WHERE id=? AND status='active' AND role<>'bot'`, query, user)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}

func ClearSearches(ctx context.Context, db sqlite.Execer, user int64) error {
	_, err := Searches.Where(Searches.UserID.Eq(user)).DeleteAll(ctx, db)
	return err
}
