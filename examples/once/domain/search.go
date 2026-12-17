package domain

import (
	"context"
	"database/sql"
	"slices"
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

func indexMessage(ctx context.Context, tx *sqlite.Tx, id int64, text, filename string) error {
	if strings.TrimSpace(text) == "" {
		text = filename
	}
	_, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO message_search_index(rowid,body) VALUES(?,?)", id, text)
	return err
}

// Keep the FTS cursor outermost. Walk newest first until 100 visible
// messages have matched, even across long runs of private results.
const searchSQL = postFields + "," + roomTitle + ",m.created_at/1000," + avatarFields + `
 FROM message_search_index idx CROSS JOIN messages m ON m.id=idx.rowid
 CROSS JOIN memberships a ON a.room_id=m.room_id AND a.user_id=?1
 JOIN rooms r ON r.id=m.room_id
 JOIN users viewer ON viewer.id=a.user_id AND viewer.status='active'
 JOIN users u ON u.id=m.creator_id` + avatarJoins + `
 LEFT JOIN message_files f ON f.message_id=m.id
 WHERE idx.body MATCH ?2
 ORDER BY idx.rowid DESC LIMIT 100`

func SearchMessages(ctx context.Context, db *sql.DB, viewer int64, query, host string) ([]Post, error) {
	words := strings.Fields(SearchQuery(query))
	if len(words) == 0 {
		return nil, nil
	}
	// Quote every word so AND, OR, NOT and NEAR remain literal terms.
	match := "\"" + strings.Join(words, "\" \"") + "\""
	return sqlite.Snapshot(ctx, db, func(db sqlite.DB) ([]Post, error) {
		rows, err := db.QueryContext(ctx, searchSQL, viewer, match)
		if err != nil {
			return nil, err
		}
		posts, sources, err := readPosts(rows, true)
		if err != nil {
			return nil, err
		}
		// Resolve signed slots in the room that owns each message.
		rooms := make(map[int64][]int)
		for i, p := range posts {
			rooms[p.RoomID] = append(rooms[p.RoomID], i)
		}
		for room, indices := range rooms {
			texts := make([]string, len(indices))
			for i, j := range indices {
				texts[i] = sources[j]
			}
			bodies, err := messageBodies(ctx, db, room, texts, host)
			if err != nil {
				return nil, err
			}
			for i, j := range indices {
				posts[j].Body = bodies[i].content
			}
		}
		slices.Reverse(posts)
		return posts, loadBoosts(ctx, db, viewer, posts)
	})
}

// ReindexMessages rebuilds from stored markup in bounded write transactions.
// Newer writes update the same index themselves, so an interrupted run can restart.
func ReindexMessages(ctx context.Context, db *sql.DB) error {
	var after int64
	for {
		next, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int64, error) {
			rows, err := tx.QueryContext(ctx, `SELECT m.id,m.body,coalesce(f.filename,'')
 FROM messages m LEFT JOIN message_files f ON f.message_id=m.id
 WHERE m.id>? ORDER BY m.id LIMIT 100`, after)
			if err != nil {
				return 0, err
			}
			defer rows.Close()
			var last int64
			for rows.Next() {
				var body, name string
				if err := rows.Scan(&last, &body, &name); err != nil {
					return 0, err
				}
				// Keep attachment boundaries without persisting a revocable label.
				docs, err := previews{}.scan(ctx, tx, []string{body}, "")
				if err != nil {
					return 0, err
				}
				plain, err := docs[0].Display(nil, "@")
				if err != nil {
					return 0, err
				}
				if err := indexMessage(ctx, tx, last, plain.Text, name); err != nil {
					return 0, err
				}
			}
			return last, rows.Err()
		})
		if err != nil || next == 0 {
			return err
		}
		after = next
	}
}
