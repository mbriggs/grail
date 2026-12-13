package models

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"grail/record"
)

// Each transaction starts with the table's fixed timestamp default.
// A conflict may advance it only on the third write.
func testNativeUpserts(t *testing.T, conn *pgx.Conn) {
	ctx := t.Context()
	baseline := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	p := Products
	a, b := json.RawMessage("[1]"), json.RawMessage("[ 1 ]")
	point := pgtype.Point{P: pgtype.Vec2{X: 1, Y: 2}, Valid: true}
	poly := pgtype.Polygon{P: []pgtype.Vec2{{X: 1}, {Y: 1}, {}}, Valid: true}
	for _, tc := range []struct {
		name                   string
		initial, same, changed record.Assignment[Product]
	}{
		{"json", p.Doc.Set(a), p.Doc.Set(a), p.Doc.Set(b)},
		{"xml", p.Markup.Set("<a/>"), p.Markup.Set("<a/>"), p.Markup.Set("<b/>")},
		{"point", p.Location.Null(), p.Location.Null(), p.Location.Set(point)},
		{"polygon", p.Outline.Set(poly), p.Outline.Set(poly), p.Outline.Null()},
		{"json array", p.Samples.Set([]json.RawMessage{a}), p.Samples.Set([]json.RawMessage{a}), p.Samples.Set([]json.RawMessage{b})},
		{"jsonb", p.Data.Set(a), p.Data.Set(b), p.Data.Set(json.RawMessage("[2]"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := conn.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			for i, field := range []record.Assignment[Product]{tc.initial, tc.same, tc.changed} {
				rows, err := UpsertProducts(ctx, tx, []record.Row[Product]{{p.ID.Set(5000), field}}, record.UpsertOptions[Product]{})
				if err != nil {
					t.Fatal(i, err)
				}
				if len(rows) != 1 {
					t.Fatal(i, rows)
				}
				stamp := rows[0].UpdatedAt
				if i < 2 && !stamp.Equal(baseline) || i == 2 && !stamp.After(baseline) {
					t.Fatalf("write %d: unexpected timestamp %v", i, stamp)
				}
			}
		})
	}
}
