package chat

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/richtext"
)

// SearchQuery follows Once by replacing each non-word character with a space,
// including punctuation between words. It preserves spelling and spacing for
// recent searches.
func SearchQuery(raw string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsNumber(r) || unicode.Is(unicode.Pc, r) {
			return r
		}
		return ' '
	}, raw)
}

func indexMessage(ctx context.Context, tx *sqlite.Tx, id int64, text, filename string) error {
	return writeIndex(ctx, tx, id, plainTextBody(text, filename))
}

func SearchMessages(ctx context.Context, db *sql.DB, viewer int64, query, host string) ([]Post, error) {
	words := strings.Fields(SearchQuery(query))
	if len(words) == 0 {
		return nil, nil
	}
	// Quote every word so AND, OR, NOT and NEAR remain literal terms.
	match := "\"" + strings.Join(words, "\" \"") + "\""
	return sqlite.Snapshot(ctx, db, func(db sqlite.DB) ([]Post, error) {
		return searchPosts(ctx, sqlite.Wrap(db), viewer, match, host)
	})
}

func searchPosts(ctx context.Context, db record.DB, viewer int64, match, host string) ([]Post, error) {
	posts, sources, err := readPosts(searchCards(ctx, db, viewer, match))
	if err != nil {
		return nil, err
	}
	err = presentPosts(ctx, db, viewer, posts, sources, host)
	slices.Reverse(posts)
	return posts, err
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
	page, err := ReindexPage(ctx, tx, after, size)
	if err != nil || len(page) == 0 {
		return 0, err
	}
	sources := make([]string, len(page))
	for i, e := range page {
		sources[i] = e.Body
	}
	a := attachments{previews: previews{}}
	docs, err := a.scan(ctx, tx, sources)
	if bad, ok := errors.AsType[*richtext.ScanError](err); ok {
		return 0, fmt.Errorf("reindex message %d: %w", page[bad.Index].ID, bad.Err)
	}
	if err != nil {
		return 0, err
	}
	ids := make([]int64, len(page))
	bodies := make([]string, len(page))
	for i, e := range page {
		// Keep attachment boundaries without persisting a revocable label.
		plain, displayErr := docs[i].Display(nil, "@")
		if displayErr != nil {
			return 0, fmt.Errorf("reindex message %d: %w", e.ID, displayErr)
		}
		ids[i] = e.ID
		bodies[i] = plainTextBody(plain.Text, e.Filename)
	}
	err = indexPage(ctx, tx, ids, bodies)
	if len(page) < size {
		return 0, err
	}
	return page[len(page)-1].ID, err
}
