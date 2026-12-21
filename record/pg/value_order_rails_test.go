package pg_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

func TestRailsValueOrder(t *testing.T) {
	ctx := t.Context()
	const setup = `CREATE TEMPORARY TABLE books(id integer PRIMARY KEY, format text, shelf integer);
 INSERT INTO books VALUES(1,'paper',1),(2,'digital',1),(3,NULL,2),(4,'letter',2),(5,'audio',1),(6,'paper',2)`
	db, want := railsComparison(t, `
class Book < ActiveRecord::Base; end
ActiveRecord::Base.connection.execute("`+setup+`")
q=Book.all
scopes=[
 q.in_order_of(:id,[4,2,3,2]),
 q.in_order_of(:format,["digital",["paper",nil,"audio"],"letter"]),
 q.in_order_of(:format,[nil,"letter"]),
 q.in_order_of(:format,["letter","paper"],filter:false),
 q.in_order_of(:format,[]), q.in_order_of(:format,[],filter:false),
 q.order(:shelf).in_order_of(:format,[nil,"paper","digital"],filter:false),
 q.in_order_of(Arel.sql("upper(format)"),["AUDIO","PAPER"]),
 q.in_order_of(:format,[nil]),
 q.in_order_of(:id,[[3,2],[5,4]]).limit(2).offset(1)]
puts JSON.generate(scopes.map { |s| s.order(:id).pluck(:id) })
`)
	if _, err := db.Exec(ctx, setup); err != nil {
		t.Fatal(err)
	}
	type book struct{}
	q := pgRelation[book]("", "books")
	id := arel.Column[*book, int32]("id")
	format := arel.TextColumn[*book]("format")
	shelf := arel.Column[*book, int32]("shelf")
	scopes := []record.Relation[book]{
		q.InOrderOf(arel.Values(id, 4, 2, 3, 2)),
		q.InOrderOf(arel.Values(format, "digital").ThenNull("paper", "audio").Then("letter")),
		q.InOrderOf(arel.Values(format).ThenNull().Then("letter")),
		q.InOrderOf(arel.Values(format, "letter", "paper").KeepOthers()),
		q.InOrderOf(arel.Values(format)), q.InOrderOf(arel.Values(format).KeepOthers()),
		q.Order(shelf.Asc()).InOrderOf(arel.Values(format).ThenNull().Then("paper", "digital").KeepOthers()),
		q.InOrderOf(arel.Values(format.Upper(), "AUDIO", "PAPER")),
		q.InOrderOf(arel.Values(format).ThenNull()),
		q.InOrderOf(arel.Values(id).ThenGroup(3, 2).ThenGroup(5, 4)).Limit(2).Offset(1),
	}
	var got [][]int32
	for _, s := range scopes {
		ids, err := record.Pluck(ctx, pgdb.Wrap(db), id.SelectFrom(s.Order(id.Asc())))
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, ids)
	}
	data, err := json.Marshal(got)
	if err != nil || !bytes.Equal(data, bytes.TrimSpace(want)) {
		t.Fatalf("Rails %s\nGrail %s (%v)", want, data, err)
	}
}
