package cache

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

// Test-only comparison with Solid Cache Entry::Size::Estimate. With 60k
// dense IDs and the default 10k outliers, the sample fraction is 1/5.
// Use a fixed population of live, unleased values. The extra columns and
// covering indexes also apply to the exact run.
func capacityFixture(t testing.TB) (*pgxpool.Pool, int64) {
	t.Helper()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	_, err := db.Exec(ctx, `
 ALTER TABLE grail_cache.entries
 ADD COLUMN bytes integer GENERATED ALWAYS AS (octet_length(key)+octet_length(value)) STORED,
 ADD COLUMN bucket bigint GENERATED ALWAYS AS (('x'||substr(md5(key),1,8))::bit(32)::bigint) STORED;
 INSERT INTO grail_cache.entries(namespace,key,value,expires_at)
 SELECT 'labels',n::text::bytea,repeat('x',64+n%320)::bytea,'infinity'
 FROM generate_series(1,60000)n;
 CREATE INDEX capacity_size ON grail_cache.entries(namespace,bytes DESC);
 CREATE INDEX capacity_bucket ON grail_cache.entries(namespace,bucket,bytes)`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "VACUUM ANALYZE grail_cache.entries"); err != nil {
		t.Fatal(err)
	}
	var total int64
	if err := db.QueryRow(ctx, "SELECT sum(octet_length(key)+octet_length(value)) FROM grail_cache.entries").Scan(&total); err != nil {
		t.Fatal(err)
	}
	return db, total
}

// Sweep the possible starts of a contiguous hash interval. Retain ties at
// the outlier cutoff just as Solid Cache's up_to_byte_size does.
const sampledCapacity = `WITH largest AS (
 SELECT sum(bytes) AS total,min(bytes) AS cutoff FROM (
 SELECT bytes FROM grail_cache.entries WHERE namespace='labels'
 ORDER BY bytes DESC LIMIT 10000) AS top_rows
), estimate AS (
 SELECT total+5*(SELECT coalesce(sum(bytes),0) FROM grail_cache.entries
 WHERE namespace='labels' AND bytes<=cutoff
 AND bucket BETWEEN $1::bigint AND $1::bigint+858993459) AS size FROM largest
)`

const sampledPrune = sampledCapacity + `, candidates AS (
 SELECT id FROM grail_cache.entries WHERE namespace='labels'
 AND (SELECT size FROM estimate)>$2 ORDER BY id LIMIT 300
), victims AS (SELECT id FROM candidates ORDER BY random() LIMIT 100)
 DELETE FROM grail_cache.entries USING victims WHERE entries.id=victims.id`

func sampleStart(i int) int64 { return int64(i%51) * 3435973836 / 50 }

func TestCapacityEstimate(t *testing.T) {
	db, total := capacityFixture(t)
	store := Store{DB: pg.Wrap(db), Namespace: "labels"}
	if n, err := store.Prune(t.Context(), Limits{MaxBytes: total + total/200}, 100); err != nil || n != 0 {
		t.Fatal("exact sweep with headroom", n, err)
	}
	var over, under int
	for i := range 51 {
		var estimate int64
		if err := db.QueryRow(t.Context(), sampledCapacity+" SELECT size FROM estimate", sampleStart(i)).Scan(&estimate); err != nil {
			t.Fatal(err)
		}
		if estimate > total+total/200 {
			over++
		}
		if estimate <= total-total/200 {
			under++
		}
	}
	t.Logf("51 intervals at 0.5%% headroom or excess: %d unnecessary sweeps, %d missed sweeps", over, under)
	if n, err := store.Prune(t.Context(), Limits{MaxBytes: total - total/200}, 100); err != nil || n != 100 {
		t.Fatal("exact sweep over capacity", n, err)
	}
	if over == 0 || under == 0 {
		t.Fatal("fixture no longer exercises both errors")
	}
}

func BenchmarkCapacityEviction(b *testing.B) {
	db, total := capacityFixture(b)
	for _, method := range []string{"exact", "sampled"} {
		b.Run(method, func(b *testing.B) {
			ctx := b.Context()
			limit := total * 9 / 10
			var i int
			b.ReportAllocs()
			for b.Loop() {
				tx, err := db.Begin(ctx)
				if err != nil {
					b.Fatal(err)
				}
				var n int64
				if method == "exact" {
					n, err = (Store{DB: pg.Wrap(tx), Namespace: "labels"}).Prune(ctx, Limits{MaxBytes: limit}, 100)
				} else {
					tag, e := tx.Exec(ctx, sampledPrune, sampleStart(i), limit)
					n, err = tag.RowsAffected(), e
				}
				rollback := tx.Rollback(context.Background())
				if err != nil || rollback != nil || n != 100 {
					b.Fatal(n, err, rollback)
				}
				i++
			}
		})
	}
}
