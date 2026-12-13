package chat

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"grail/record"
)

const historySize = 10

var ErrSearch = errors.New("Enter search words using at most 1024 bytes.")
var separators = regexp.MustCompile(`[^\p{L}\p{M}\p{N}\p{Pc}]+`)

// SearchTerm keeps Unicode word characters and treats punctuation as spaces.
func SearchTerm(raw string) (string, error) {
	if len(raw) > 1024 {
		return "", ErrSearch
	}
	return strings.TrimSpace(separators.ReplaceAllString(raw, " ")), nil
}

// SearchMessages applies membership before the limit so private traffic
// cannot crowd reachable matches out of the result.
func (u User) SearchMessages(ctx context.Context, db record.DB, query string) ([]Message, error) {
	term, err := SearchTerm(query)
	if err != nil {
		return nil, err
	}
	matches := Messages.None()
	if term != "" {
		matches = u.reachableMessages().Where(Messages.SearchDocument.PlainSearch("simple", term))
	}
	rows, err := matches.Order(Messages.ID.Desc()).Limit(100).Preload(Messages.Creator).All(ctx, db)
	slices.Reverse(rows)
	return rows, err
}

func (u User) RecentSearches() record.Relation[Search] {
	return Users.Searches.For(u).Order(Searches.UpdatedAt.Desc(), Searches.ID.Desc()).Limit(historySize)
}

// Serialize history updates and clears per user, including the first search
// when there are no history rows to lock.
func (u User) changeHistory(ctx context.Context, db record.Database, change func(pgx.Tx, record.Relation[Search]) error) error {
	return record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := record.Pick(ctx, tx, Users.ID.SelectFrom(Users.Where(Users.ID.Eq(u.ID)).ForNoKeyUpdate())); err != nil {
			return err
		}
		return change(tx, Users.Searches.For(u))
	})
}

func (u User) RecordSearch(ctx context.Context, db record.Database, raw string) (string, error) {
	term, err := SearchTerm(raw)
	if err != nil || term == "" {
		return "", ErrSearch
	}
	err = u.changeHistory(ctx, db, func(tx pgx.Tx, history record.Relation[Search]) error {
		search, created, err := FindOrCreateSearch(ctx, tx, record.Lookup[Search]{Match: history.Where(Searches.QueryColumn.Eq(term)), UniqueIndex: "searches_user_id_query_key"})
		if err != nil {
			return err
		}
		if !created {
			_, err = TouchSearch(ctx, tx, search.ID)
			return err
		}
		_, err = history.ExcludingQuery(u.RecentSearches()).DeleteAll(ctx, tx)
		return err
	})
	return term, err
}

func (u User) ClearSearches(ctx context.Context, db record.Database) error {
	return u.changeHistory(ctx, db, func(tx pgx.Tx, history record.Relation[Search]) error {
		_, err := history.DeleteAll(ctx, tx)
		return err
	})
}
