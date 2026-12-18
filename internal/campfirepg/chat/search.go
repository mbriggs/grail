package chat

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/record"
)

const historySize = 10

var ErrSearch = errors.New("Enter search words using at most 1024 bytes.")
var separators = regexp.MustCompile(`[^\p{L}\p{M}\p{N}\p{Pc}]+`)

// SearchTerm keeps Unicode word characters and treats punctuation as spaces.
func SearchTerm(raw string) (string, error) {
	if len(raw) > 1024 || !utf8.ValidString(raw) {
		return "", ErrSearch
	}
	return strings.TrimSpace(separators.ReplaceAllString(raw, " ")), nil
}

// An explicit filter with no searchable words must never widen the scope.
func matchingMessages(q record.Relation[Message], query string) (record.Relation[Message], error) {
	term, err := SearchTerm(query)
	if err != nil || term == "" {
		return q.None(), err
	}
	return q.Where(Messages.SearchDocument.PlainSearch("simple", term)), nil
}

// SearchMessages applies membership before the limit so private traffic
// cannot crowd reachable matches out of the result.
func (u User) SearchMessages(ctx context.Context, db record.DB, query string) ([]Message, error) {
	matches, err := matchingMessages(u.reachableMessages(), query)
	if err != nil {
		return nil, err
	}
	rows, err := matches.Order(Messages.ID.Desc()).Limit(100).Preload(Messages.Creator, MessageBoosts()).All(ctx, db)
	slices.Reverse(rows)
	return rows, err
}

func (u User) RecentSearches() record.Relation[Search] {
	return Users.Searches.For(u).Order(Searches.UpdatedAt.Desc(), Searches.ID.Desc()).Limit(historySize)
}

// Serialize history updates and clears per user, including the first search
// when there are no history rows to lock.
func (u User) changeHistory(ctx context.Context, db record.DB, change func(pgx.Tx, record.Relation[Search]) error) error {
	return record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := record.Pick(ctx, tx, Users.ID.SelectFrom(Users.Where(Users.ID.Eq(u.ID)).ForNoKeyUpdate())); err != nil {
			return err
		}
		return change(tx, Users.Searches.For(u).Relation)
	})
}

func (u User) RecordSearch(ctx context.Context, db record.DB, raw string) (string, error) {
	term, err := SearchTerm(raw)
	if err != nil || term == "" {
		return "", ErrSearch
	}
	err = u.changeHistory(ctx, db, func(tx pgx.Tx, history record.Relation[Search]) error {
		search, created, err := Searches.FindOrCreate(ctx, tx, record.Lookup[Search]{Match: history.Where(Searches.QueryColumn.Eq(term)), UniqueIndex: "searches_user_id_query_key"})
		if err != nil {
			return err
		}
		if !created {
			_, err = Searches.Touch(ctx, tx, search.ID)
			return err
		}
		_, err = history.ExcludingQuery(u.RecentSearches()).DeleteAll(ctx, tx)
		return err
	})
	return term, err
}

func (u User) ClearSearches(ctx context.Context, db record.DB) error {
	return u.changeHistory(ctx, db, func(tx pgx.Tx, history record.Relation[Search]) error {
		_, err := history.DeleteAll(ctx, tx)
		return err
	})
}
