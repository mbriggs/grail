package pg_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/signed"
)

// This bounded import assumes Rails writers are drained before the final
// attempt. A table lock protects the rewrite. Old writers must stay offline after commit.
type exportedLink struct {
	Ciphertext, URL *string
	ID, Version     int64
}

func cutoverLinks(ctx context.Context, db *pgx.Conn, keys *signed.Encryptor[destination], rows []exportedLink) error {
	return nativeTransactionFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "LOCK TABLE links IN ACCESS EXCLUSIVE MODE"); err != nil {
			return err
		}
		var count int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM links").Scan(&count); err != nil {
			return err
		}
		if count != len(rows) {
			return record.ErrStale
		}
		for i, row := range rows {
			if (i > 0 && rows[i-1].ID >= row.ID) || (row.URL == nil) != (row.Ciphertext == nil) {
				return record.ErrStale
			}
			var sealed *string
			if row.URL != nil {
				value, err := parseDestination(*row.URL)
				if err != nil {
					return err
				}
				data, err := keys.Encrypt(value, time.Time{})
				if err != nil {
					return err
				}
				sealed = &data
			}
			tag, err := tx.Exec(ctx, `UPDATE links SET target=$1
                WHERE id=$2 AND lock_version=$3 AND target IS NOT DISTINCT FROM $4`, sealed, row.ID, row.Version, row.Ciphertext)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return record.ErrStale
			}
		}
		return nil
	})
}

func TestRailsEncryptedCutover(t *testing.T) {
	db, out := railsComparison(t, `
ActiveRecord::Encryption.configure(primary_key: "primary", deterministic_key: "deterministic", key_derivation_salt: "salt")
ActiveRecord::Base.connection.execute("CREATE TABLE links(id bigserial PRIMARY KEY,target text,lock_version bigint NOT NULL DEFAULT 0)")
class Link < ActiveRecord::Base
  encrypts :target
end
def export
  Link.order(:id).map do |link|
    { ID: link.id, Version: link.lock_version, Ciphertext: link.target_before_type_cast, URL: link.target }
  end
end
Link.create!(target: nil)
link = Link.create!(target: "https://example.org/first")
early = export
Link.create!(target: "https://example.org/third")
before_edit = export
link.update!(target: "https://Example.org/new?q=2")
before_raw = export
Link.where(id: link.id).update_all(target: "https://example.org/final?q=3", lock_version: link.lock_version)
latest = export
Link.transaction do
  Link.connection.execute("UPDATE links SET target='unreadable' WHERE id=3")
  begin
    export
    raise "expected decryption failure"
  rescue ActiveRecord::Encryption::Errors::Decryption
    raise ActiveRecord::Rollback
  end
end
print JSON.generate([early, before_edit, before_raw, latest])
`)
	var snapshots [][]exportedLink
	if err := json.Unmarshal(out, &snapshots); err != nil || len(snapshots) != 4 {
		t.Fatal("invalid Rails export", err)
	}
	keys, err := signed.NewEncryptor[destination]("links.target", bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	latest := snapshots[3]
	if len(latest) != 3 || latest[1].Version != 1 || snapshots[2][1].Version != 1 {
		t.Fatal("missing same-version edit")
	}
	duplicate := []exportedLink{latest[0], latest[1], latest[1]}
	for i, stale := range [][]exportedLink{snapshots[0], snapshots[1], snapshots[2], duplicate} {
		if err := cutoverLinks(ctx, db, keys, stale); !errors.Is(err, record.ErrStale) {
			t.Fatalf("attempt %d: %v", i, err)
		}
		var intact bool
		err := db.QueryRow(ctx, `SELECT target=$1 AND lock_version=1 FROM links WHERE id=2`, latest[1].Ciphertext).Scan(&intact)
		if err != nil || !intact {
			t.Fatal("partial migration", i, err)
		}
	}
	if err := cutoverLinks(ctx, db, keys, latest); err != nil {
		t.Fatal(err)
	}
	links := pgStore[shortLink]("", "links", []string{"id"}, []string{"target"}, nil).WithLockVersion()
	for i, want := range []destination{{}, {"example.org", "/final", "q=3"}, {"example.org", "/third", ""}} {
		row, err := links.Find(ctx, pgdb.Wrap(db), int64(i+1))
		if err != nil || row.LockVersion != latest[i].Version || (row.Target == nil) != (i == 0) {
			t.Fatal("unexpected imported row", i, err)
		}
		if row.Target != nil {
			got, err := keys.Decrypt(*row.Target)
			if err != nil || got != want {
				t.Fatal("unexpected destination", i, err)
			}
		}
	}
}
