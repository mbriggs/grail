package model_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/mbriggs/grail/model"
)

func TestReferences(t *testing.T) {
	type review struct{}
	type connection struct{ queries []string }
	db := new(connection)
	fail := errors.New("read failure")
	product := model.Field[review, int64]("product_id")
	author := model.Field[review, int64]("author_id")
	check := func(key string, found bool, err error) func(context.Context, *connection) (bool, error) {
		return func(ctx context.Context, tx *connection) (bool, error) {
			if ctx != t.Context() || tx != db {
				t.Fatal("lost request or transaction")
			}
			tx.queries = append(tx.queries, key)
			return found, err
		}
	}
	refs := model.References[review, *connection]{
		{Field: product, Message: "missing product", Exists: check("product", false, nil)},
		{Field: author, Message: "missing author", Exists: check("author", false, nil)},
	}
	err := refs.Validate(t.Context(), db)
	issues, ok := errors.AsType[model.Errors[review]](err)
	if !ok || !issues.Has(product) || !issues.Has(author) || !slices.Equal(db.queries, []string{"product", "author"}) {
		t.Fatal(err, db.queries)
	}
	refs[1].Exists = check("author", false, fail)
	if err := refs.Validate(t.Context(), db); !errors.Is(err, fail) {
		t.Fatal(err)
	}
	refs[0].Exists = check("product", true, nil)
	refs[1].Exists = check("author", true, nil)
	if err := refs.Validate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
}
