package record_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/record/internal/core"
)

func TestSyncMissingChild(t *testing.T) {
	type item struct{ ID int64 }
	failure := errors.New("cleanup failed")
	var result error
	scan := func(context.Context, int, arel.Statement) (item, error) {
		return item{}, result
	}
	store := core.NewStoreFor("", "items", []string{"id"}, []string{"name"}, nil, scan, sqlcore.ClockTimestamp[*item]())
	owner := store.Table().Where(arel.Column[*item, int64]("owner").Eq(1))
	items := store.ForOwner(owner, func(row item, _ bool) ([]any, core.Row[item], error) {
		if row.ID == 0 {
			return nil, nil, nil
		}
		return []any{row.ID}, nil, nil
	})
	for _, remove := range []bool{false, true} {
		write := func(id int64) error {
			_, err := items.Sync(t.Context(), 0, &item{ID: id}, remove, arel.Column[*item, string]("name").Set("new"))
			return err
		}
		result = nil
		if err := write(0); err == nil {
			t.Error("accepted a draft for an existing row")
		}
		result = sql.ErrNoRows
		if err := write(1); !errors.Is(err, core.ErrStale) {
			t.Error(remove, err)
		}
		result = errors.Join(sql.ErrNoRows, failure)
		if err := write(1); errors.Is(err, core.ErrStale) || !errors.Is(err, failure) {
			t.Error("lost a cleanup error", remove, err)
		}
	}
}
