package chat

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"unicode"

	"github.com/mbriggs/grail/examples/campfire/accounts"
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

const writeIndex = "INSERT OR REPLACE INTO message_search_index(rowid,body) VALUES(?,?)"

func searchText(text, filename string) string {
	if strings.TrimSpace(text) == "" {
		return filename
	}
	return text
}

func indexMessage(ctx context.Context, tx *sqlite.Tx, id int64, text, filename string) error {
	_, err := tx.ExecContext(ctx, writeIndex, id, searchText(text, filename))
	return err
}

// Keep the FTS cursor outermost. Walk newest first until 100 visible
// messages have matched, even across long runs of private results.
const searchSQL = postFields + "," + searchRoomTitle + `
 FROM message_search_index idx CROSS JOIN messages m ON m.id=idx.rowid
 CROSS JOIN memberships a ON a.room_id=m.room_id AND a.user_id=?1
 JOIN rooms r ON r.id=m.room_id
 JOIN users viewer ON viewer.id=a.user_id AND viewer.status='active'
 JOIN users u ON u.id=m.creator_id` + accounts.AvatarJoins + `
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
		return searchPosts(ctx, db, viewer, match, host)
	})
}

func searchPosts(ctx context.Context, db sqlite.DB, viewer int64, match, host string) ([]Post, error) {
	rows, err := db.QueryContext(ctx, searchSQL, viewer, match)
	if err != nil {
		return nil, err
	}
	posts, sources, err := readPosts(rows)
	if err != nil {
		return nil, err
	}
	bodies, err := pageBodies(ctx, db, func(i int) int64 { return posts[i].RoomID }, sources, host)
	if err != nil {
		return nil, err
	}
	for i := range posts {
		posts[i].Body = bodies[i].content
	}
	slices.Reverse(posts)
	return posts, loadBoosts(ctx, db, viewer, posts)
}

// ReindexMessages rebuilds from stored markup in bounded write transactions.
// Newer writes update the same index themselves, so an interrupted run can restart.
func ReindexMessages(ctx context.Context, db *sql.DB) error {
	var after int64
	for {
		next, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int64, error) {
			return reindexPage(ctx, tx, after)
		})
		if err != nil || next == 0 {
			return err
		}
		after = next
	}
}

func reindexPage(ctx context.Context, tx *sqlite.Tx, after int64) (int64, error) {
	const size = 100
	type entry struct {
		id             int64
		body, filename string
	}
	page, err := sqlite.Collect(ctx, tx, `SELECT m.id,m.body,coalesce(f.filename,'')
 FROM messages m LEFT JOIN message_files f ON f.message_id=m.id
 WHERE m.id>? ORDER BY m.id LIMIT ?`, []any{after, size}, func(row sqlite.Row) (entry, error) {
		var e entry
		err := row.Scan(&e.id, &e.body, &e.filename)
		return e, err
	})
	if err != nil || len(page) == 0 {
		return 0, err
	}
	sources := make([]string, len(page))
	for i, e := range page {
		sources[i] = e.body
	}
	a := attachments{previews: previews{}}
	docs, err := a.scan(ctx, tx, sources, "")
	if err != nil {
		return 0, err
	}
	args := make([]any, 0, 2*len(page))
	for i, e := range page {
		// Keep attachment boundaries without persisting a revocable label.
		plain, err := docs[i].Display(nil, "@")
		if err != nil {
			return 0, err
		}
		args = append(args, e.id, searchText(plain.Text, e.filename))
	}
	_, err = tx.ExecContext(ctx, writeIndex+strings.Repeat(",(?,?)", len(page)-1), args...)
	if len(page) < size {
		return 0, err
	}
	return page[len(page)-1].id, err
}
