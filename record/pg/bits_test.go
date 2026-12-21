package pg_test

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

func TestBitChanges(t *testing.T) {
	type row struct{}
	flags := arel.Column[*row, pgtype.Bits]("flags")
	masks := arel.Column[*row, []pgtype.Bits]("masks")
	// Each pair differs at exactly one position, including padding.
	for n := int32(1); n <= 32; n++ {
		a := pgtype.Bits{Valid: true, Len: n, Bytes: make([]byte, (n+7)/8)}
		for bit := 0; bit < 8*len(a.Bytes); bit++ {
			b := pgtype.Bits{Valid: true, Len: n, Bytes: make([]byte, len(a.Bytes))}
			b.Bytes[bit/8] = 128 >> (bit % 8)
			var d record.Diff[row]
			record.Compare(&d, flags, a, b, pgdb.Equal)
			record.Compare(&d, masks, []pgtype.Bits{a, a}, []pgtype.Bits{a, b}, pgdb.Equal)
			if d.Changed(flags) != (bit < int(n)) || d.Changed(masks) != (bit < int(n)) {
				t.Fatalf("length %d bit %d: %v", n, bit, d.Names())
			}
		}
	}
	empty := pgtype.Bits{Valid: true}
	for _, tc := range []struct {
		a, b    pgtype.Bits
		changed bool
	}{
		{empty, pgtype.Bits{Valid: true, Bytes: []byte{}}, false},
		{empty, pgtype.Bits{}, true},
		{pgtype.Bits{}, pgtype.Bits{Len: 1, Bytes: []byte{128}}, false},
		{empty, pgtype.Bits{Valid: true, Len: 1}, true},
		{empty, pgtype.Bits{Valid: true, Bytes: []byte{0}}, true},
		{pgtype.Bits{Valid: true, Len: 9, Bytes: []byte{0}}, pgtype.Bits{Valid: true, Len: 9, Bytes: []byte{1}}, true},
	} {
		var d record.Diff[row]
		record.Compare(&d, flags, tc.a, tc.b, pgdb.Equal)
		if d.Any() != tc.changed {
			t.Fatal(tc)
		}
	}
}
