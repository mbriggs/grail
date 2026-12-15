package sqlite_test

import (
	"testing"
	"time"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestDeferredCompositeKey(t *testing.T) {
	db := open(t)
	ctx := t.Context()
	_, err := db.ExecContext(ctx, `CREATE TABLE assets(region TEXT, digest BLOB, updated_at DATETIME, lock_version INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(region,digest)) WITHOUT ROWID;
	INSERT INTO assets(region,digest) VALUES('a',X'01'),('a',X'02')`)
	must(t, err)
	type asset struct {
		region  string
		digest  []byte
		at      *time.Time
		version int64
	}
	q := sqlite.From("", "assets", []string{"region", "digest", "updated_at", "lock_version"}, func(a *asset) []any { return []any{&a.region, &a.digest, &a.at, &a.version} })
	store := sqlite.NewStore("", "assets", []string{"region", "digest"}, []string{"updated_at"}, []string{"updated_at"}, q).WithLockVersion()
	var before, after time.Time
	_, err = sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
		digest := []byte{1}
		keys := []any{"a", digest, int64(0)}
		must(t, store.TouchLater(ctx, tx, keys))
		before = time.Now().UTC()
		must(t, store.TouchLater(ctx, tx, []any{"a", []byte{1}, int64(0)}, record.TouchOptions[asset]{}))
		after = time.Now().UTC()
		digest[0] = 2
		keys[0] = "b"
		row, err := store.Find(ctx, tx, "a", []byte{1})
		if err != nil || row.at != nil || row.version != 0 {
			t.Fatal(row, err)
		}
		return 0, nil
	})
	must(t, err)
	row, err := store.Find(ctx, db, "a", []byte{1})
	if err != nil || row.version != 1 || row.at == nil || row.at.Before(before) || row.at.After(after) {
		t.Fatal(row, err)
	}
	row, err = store.Find(ctx, db, "a", []byte{2})
	if err != nil || row.version != 0 || row.at != nil {
		t.Fatal(row, err)
	}
}
