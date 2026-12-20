package recordgen_test

import (
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/querydescribe"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/recordgen"
	"github.com/mbriggs/grail/schema"
	"github.com/mbriggs/grail/schema/sqlite"
)

const querySchema = `CREATE TABLE items(id BIGINT PRIMARY KEY NOT NULL, label TEXT NOT NULL);
CREATE TABLE item_notes(id BIGINT PRIMARY KEY NOT NULL, item_id BIGINT NOT NULL REFERENCES items(id), body TEXT NOT NULL);
CREATE TABLE entries(
  site_id BIGINT NOT NULL, id BIGINT NOT NULL, label TEXT NOT NULL DEFAULT 'entry',
  note TEXT, day DATE NOT NULL, hits BIGINT NOT NULL DEFAULT 0, lock_version BIGINT NOT NULL DEFAULT 0,
  PRIMARY KEY(site_id,id)
);
CREATE UNIQUE INDEX entries_by_day ON entries(site_id,day);
CREATE VIEW entry_reports AS SELECT site_id,label FROM entries;`
const queryFile = `-- name: InsertItem :one
-- params: id int64, label string
-- result: id int64
INSERT INTO items(label,id) VALUES (:label,:id) RETURNING id;
-- name: ReadItems :many
-- result: id int64
SELECT a.id,b.label FROM items a LEFT JOIN items b ON b.id=a.id+1 ORDER BY a.id;
-- name: RemoveItems :execrows
-- params: id int64
DELETE FROM items WHERE id=:id OR id=:id;
-- name: ClearItems :exec
DELETE FROM items;
-- name: editItem :execrows
-- params: edit Rename, owner int64
UPDATE items SET label=coalesce(:label,label)
WHERE id=:owner AND label=:current_label AND id=:owner;
-- name: lookupItem :one
-- params: item Item
-- result: id int64
SELECT id FROM items WHERE label=:label AND id=:id;
-- name: selected :many
-- params: filter selection
-- result: label string
SELECT label FROM items WHERE id IN (SELECT value FROM json_each(:ids)) ORDER BY id;
-- name: findItem :one
-- params: id int64
-- into: Item
SELECT label,id FROM items WHERE id=:id;
-- name: allItems :many
-- into: Item
SELECT id,label FROM items ORDER BY id;
-- name: visitItems :each
-- into: Item
SELECT id,label FROM items ORDER BY id;
-- name: FirstLabel :one
SELECT label FROM items ORDER BY id LIMIT 1;
-- name: matchingLabels :many
-- params: ids []int64
-- result: label string
SELECT label FROM items WHERE id IN (SELECT value FROM json_each(:ids)) ORDER BY id;`

func TestSQLiteTypedQueries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "catalog.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	if _, execErr := db.ExecContext(t.Context(), querySchema); execErr != nil {
		t.Fatal(execErr)
	}
	file := recordgen.QueryFile{Text: queryFile + `
-- name: readStamp :one
-- result: stamp time.Time, data []byte
SELECT '2026-01-02' AS stamp,x'' AS data;
-- name: readDays :many
-- result: stamp time.Time
SELECT '2026-01-02' AS stamp;
-- name: visitDays :each
-- result: stamp time.Time
SELECT '2026-01-02' AS stamp;`, Describe: func(s string) (recordgen.Description, error) { return querydescribe.SQLite(path, s) }}
	tables, err := sqlite.Inspect(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	runTypedQueries(t, dir, recordgen.SQLite, tables, file, `
 db,err:=sql.Open("sqlite","catalog.db")
 if err!=nil{t.Fatal(err)}
 defer func(){if closeErr:=db.Close();closeErr!=nil{t.Error(closeErr)}}()
 tx,err:=db.BeginTx(ctx,nil)
 if err!=nil{t.Fatal(err)}
 rollback:=tx.Rollback
 noRows:=sql.ErrNoRows`, `"database/sql"
 _ "modernc.org/sqlite"`, "")
}

func TestPostgresTypedQueries(t *testing.T) {
	db := testdb.Postgres(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, querySchema+`
CREATE TYPE mood AS ENUM ('ready','busy');
 CREATE DOMAIN item_number AS bigint;
 CREATE TABLE metrics(id bigint PRIMARY KEY, state mood NOT NULL DEFAULT 'ready', labels text[], document jsonb, span int4range, words tsvector, elapsed interval);
INSERT INTO metrics(id,labels,document,span,words,elapsed) VALUES(1,ARRAY['tag'],'{"key":1}','[1,3)',to_tsvector('simple','word'),'1 second');
CREATE FUNCTION items_above(min_id bigint) RETURNS SETOF items LANGUAGE SQL STABLE AS
$$ SELECT * FROM items WHERE id>min_id $$;`); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	registered, loadErr := conn.Conn().LoadType(ctx, "public.item_number")
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	conn.Conn().TypeMap().RegisterType(registered)
	text := strings.ReplaceAll(queryFile, "IN (SELECT value FROM json_each(:ids))", "= ANY(@ids::bigint[])")
	text = strings.NewReplacer(":id", "@id", ":label", "@label", ":owner", "@owner", ":current_label", "@current_label").Replace(text)
	file := recordgen.QueryFile{Text: text + `
-- name: metric :one
-- params: id int64
-- into: Metric
SELECT * FROM metrics WHERE id=@id::item_number AND '$100' <> '';
-- name: windows :one
SELECT '{[2,5)}'::int4multirange AS spans, NULL::int4multirange AS missing; `, Describe: func(s string) (recordgen.Description, error) { return querydescribe.Postgres(ctx, conn.Conn(), s) }}
	tables, err := schema.Inspect(ctx, conn.Conn(), "public")
	if err != nil {
		t.Fatal(err)
	}
	invalid := file
	invalid.Text = `-- name: windows :one
-- result: spans *pgtype.Multirange[pgtype.Range[pgtype.Int4]]
SELECT NULL::int4multirange AS spans;`
	if _, genErr := recordgen.PostgreSQL.Generate("models", tables, recordgen.Options{Queries: invalid}); genErr == nil || !strings.Contains(genErr.Error(), "without a pointer") {
		t.Fatalf("explicit multirange pointer: %v", genErr)
	}
	runTypedQueries(t, t.TempDir(), recordgen.PostgreSQL, tables, file, `
 db,err:=pgx.Connect(ctx,os.Getenv("QUERY_TEST_URL"))
 if err!=nil{t.Fatal(err)}
 defer db.Close(ctx)
 tx,err:=db.Begin(ctx)
 if err!=nil{t.Fatal(err)}
 rollback:=func()error{return tx.Rollback(ctx)}
 noRows:=pgx.ErrNoRows`, `"os"
 "github.com/jackc/pgx/v5"`, db.Config().ConnString())
}

func runTypedQueries(t *testing.T, dir string, target recordgen.Target, tables []schema.Table, file recordgen.QueryFile, setup, imports, url string) {
	t.Helper()
	file.Dir = dir
	input := "package models\ntype Rename struct { CurrentLabel string; Replacement *string `db:\"label\"`; Ignored bool `db:\"-\"`; local int }\ntype selection struct { IDs []int64 `db:\"ids\"` }\n"
	if err := os.WriteFile(filepath.Join(dir, "input.go"), []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	adapter := "github.com/mbriggs/grail/record"
	dialect := "arel.PostgreSQL"
	var functionTest string
	if target == recordgen.SQLite {
		adapter += "/sqlite"
		dialect = "arel.SQLite"
		functionTest = `
 stamp,err:=readStamp(ctx,tx)
 if err!=nil||stamp.Stamp.Day()!=2||stamp.Data==nil{t.Fatal(stamp,err)}
 days,err:=readDays(ctx,tx)
 if err!=nil||len(days)!=1||!days[0].Equal(stamp.Stamp){t.Fatal(days,err)}
 dayCount:=0
 err=visitDays(ctx,tx,func(day time.Time)error{if day.Equal(stamp.Stamp){dayCount++};return nil})
 if err!=nil||dayCount!=1{t.Fatal(dayCount,err)}
 `
	} else {
		functionTest = `
 ranges,err:=windows(ctx,tx)
 if err!=nil||len(ranges.Spans)!=1||ranges.Missing!=nil{t.Fatal(ranges,err)}
 details,err:=metric(ctx,tx,1)
 if err!=nil||details.State!="ready"||details.Span==nil{t.Fatal(details,err)}
 metrics,err:=Metrics.Where(Metrics.Labels.Contains("tag"),Metrics.Document.HasKey("key"),Metrics.Span.Contains(2),Metrics.Words.PlainSearch("simple","word"),Metrics.Elapsed.IsNotNull()).Count(ctx,tx)
 if err!=nil||metrics!=1{t.Fatal(metrics,err)}
 above:=ItemsAbove(1).Where(Items.Label.Eq("second"))
 matchItem,err:=above.First(ctx,tx)
 if err!=nil||matchItem==nil||matchItem.ID!=2||!Items.IsPersisted(*matchItem){t.Fatal(matchItem,err)}
 if n,err:=ItemsAbove(2).Count(ctx,tx);err!=nil||n!=0{t.Fatal(n,err)}
 if _,err:=above.UpdateAll(ctx,tx,Items.Label.Set("changed"));err==nil{t.Fatal("updated a function")}
`
	}
	test := `package models
import ("testing"; "errors"; "time"; "github.com/mbriggs/grail/arel"; adapter "` + adapter + `"; ` + imports + `)
func TestQueries(t *testing.T){
 ctx:=t.Context()
 ` + setup + `
 for i,label:=range []string{"first","second"}{
 id,err:=InsertItem(ctx,tx,int64(i+1),label)
 if err!=nil||id!=int64(i+1){t.Fatal(id,err)}
 }
 ` + functionTest + `
 if labels,err:=matchingLabels(ctx,tx,[]int64{2,2});err!=nil||len(labels)!=1||labels[0]!="second"{t.Fatal(labels,err)}
 if labels,err:=matchingLabels(ctx,tx,nil);err!=nil||len(labels)!=0{t.Fatal(labels,err)}
 if labels,err:=selected(ctx,tx,selection{IDs:[]int64{1}});err!=nil||len(labels)!=1||labels[0]!="first"{t.Fatal(labels,err)}
 if id,err:=lookupItem(ctx,tx,Item{ID:1,Label:"first"});err!=nil||id!=1{t.Fatal(id,err)}
 rename:=Rename{CurrentLabel:"first"}
 if n,err:=editItem(ctx,tx,rename,1);err!=nil||n!=1{t.Fatal(n,err)}
 replacement:="temporary"
 rename.Replacement=&replacement
 if n,err:=editItem(ctx,tx,rename,2);err!=nil||n!=0{t.Fatal(n,err)}
 if n,err:=editItem(ctx,tx,rename,1);err!=nil||n!=1{t.Fatal(n,err)}
 first:="first"
 if n,err:=editItem(ctx,tx,Rename{CurrentLabel:replacement,Replacement:&first},1);err!=nil||n!=1{t.Fatal(n,err)}
 stop:=errors.New("stop")
 var visited []Item
 err=visitItems(ctx,tx,func(item Item)error{visited=append(visited,item);return stop})
 if err!=stop || len(visited)!=1 || visited[0].ID!=1 {t.Fatal(visited,err)}
 if original,ok:=Items.Original(visited[0]);!ok||original.Label!="first"{t.Fatal("lost revision",original)}
 if err:=visitItems(ctx,tx,func(item Item)error{visited=append(visited,item);return nil});err!=nil||len(visited)!=3||visited[2].ID!=2{t.Fatal(visited,err)}
 item,err:=findItem(ctx,tx,1)
 if err!=nil||item.ID!=1||item.Label!="first"{t.Fatal(item,err)}
 if Items.IsNew(item)||!Items.IsPersisted(item){t.Fatal("lost SQL revision")}
 note,err:=Items.ItemNotes.For(&item).Create(ctx,tx,ItemNotes.ID.Set(9),ItemNotes.Body.Set("detail"))
 if err!=nil||note.ItemID!=item.ID{t.Fatal(note,err)}
 parent,err:=ItemNotes.Item.For(&note).Take(ctx,tx)
 if err!=nil||parent==nil||parent.ID!=item.ID{t.Fatal(parent,err)}
 if _,err:=ItemNotes.Where(ItemNotes.ID.Eq(9)).DeleteAll(ctx,tx);err!=nil{t.Fatal(err)}
 item.Label="edited"
 if original,ok:=Items.Original(item);!ok||original.Label!="first"{t.Fatal("lost revision",original)}
 all,err:=allItems(ctx,tx)
 if err!=nil||len(all)!=2{t.Fatal(all,err)}
 if original,ok:=Items.Original(all[1]);!ok||original.Label!="second"{t.Fatal("lost revision",original)}
 rows,err:=ReadItems(ctx,tx)
 if err!=nil||len(rows)!=2||rows[0].ID!=1||rows[0].Label==nil||*rows[0].Label!="second"||rows[1].Label!=nil{t.Fatal(rows,err)}
 saved,err:=Items.Save(ctx,tx,item)
 if err!=nil||saved.Label!="edited"||Items.Changes(saved).Any(){t.Fatal(saved,err)}
 if check,err:=Items.Where(Items.ID.Eq(1)).Sole(ctx,tx);err!=nil||check.Label!="edited"{t.Fatal(check,err)}
 byID:=adapter.Lookup[Item]{Match:Items.Where(Items.ID.Eq(4)).CreateWith(Items.Label.Set("created"))}
 found,created,err:=Items.FindOrCreate(ctx,tx,byID)
 if err!=nil||!created||found.Label!="created"||!Items.IsPersisted(found){t.Fatal(found,created,err)}
 byID.Match=Items.Where(Items.ID.Eq(4)).CreateWith(Items.Label.Set("ignored"))
 existing,created,err:=Items.CreateOrFind(ctx,tx,byID)
 if err!=nil||created||existing.Label!="created"||!Items.IsPersisted(existing){t.Fatal(existing,created,err)}
 byID.UniqueIndex="missing"
 if _,_,err:=Items.FindOrCreate(ctx,tx,byID);err==nil{t.Fatal("accepted unknown index")}
 if _,err:=Items.Destroy(ctx,tx,4);err!=nil{t.Fatal(err)}
 draft:=Entries.New()
 if draft.Label!="entry"{t.Fatal(draft)}
 draft.SiteID=2;draft.ID=5;draft.Day=time.Date(2026,12,20,0,0,0,0,time.UTC)
 if !Entries.IsNew(draft)||Entries.IsPersisted(draft){t.Fatal("primary key changed draft state")}
 if row:=(Entry{ID:5}); Entries.IsNew(row)||Entries.IsPersisted(row){t.Fatal("tracked a literal")}
 text:="hello"
 draft.Note=&text
 initial,err:=Entries.Save(ctx,tx,draft)
 if err!=nil||initial.Note==nil||*initial.Note!="hello"{t.Fatal(initial,err)}
 if Entries.IsNew(initial)||!Entries.IsPersisted(initial)||!Entries.IsNew(draft){t.Fatal("wrong state after save")}
 if original,ok:=Entries.Original(initial); !ok||Entries.IsNew(original)||Entries.IsPersisted(original){t.Fatal("tracked a baseline")}
 *initial.Note="new"
 if !Entries.Changes(initial).Changed(Entries.Note){t.Fatal("missed nullable change")}
 initial.Note=nil
 updated,err:=Entries.Save(ctx,tx,initial)
 if err!=nil||updated.Note!=nil||updated.LockVersion!=1{t.Fatal(updated,err)}
 if _,err:=Entries.Save(ctx,tx,initial);!errors.Is(err,adapter.ErrStale){t.Fatal(err)}
 var count int
 err=Entries.FindEach(ctx,tx,adapter.BatchOptions[Entry]{Size:1,Start:&updated},func(row *Entry)error{count++;return nil})
 if err!=nil||count!=1{t.Fatal(count,err)}
 fields:=adapter.BulkRow[Entry]{Entries.SiteID.Set(2), Entries.ID.Set(8),Entries.Day.Set(draft.Day),Entries.Label.Set("updated")}
 batch:=[]adapter.BulkRow[Entry]{fields}
 if _,err:=Entries.BuildInsert(nil,adapter.InsertOptions[Entry]{});err==nil{t.Fatal("accepted empty insert")}
 ins,err:=Entries.BuildInsert(batch,adapter.InsertOptions[Entry]{Strict:true})
 if err!=nil{t.Fatal(err)}
 if sql,args,err:=ins.BuildFor(` + dialect + `);err!=nil||sql==""||len(args)<4{t.Fatal(sql,args,err)}
 up,err:=Entries.BuildUpsert(batch,adapter.UpsertOptions[Entry]{UniqueIndex:"entries_by_day"})
 if err!=nil{t.Fatal(err)}
 if sql,args,err:=up.Returning(arel.ColumnTerm[*Entry]("id")).BuildFor(` + dialect + `);err!=nil||sql==""||len(args)<4{t.Fatal(sql,args,err)}
 changes,err:=Entries.UpsertAll(ctx,tx,[]adapter.BulkRow[Entry]{fields},adapter.UpsertOptions[Entry]{UniqueIndex:"entries_by_day"})
 if err!=nil||len(changes)!=1||changes[0].ID!=5||changes[0].Label!="updated"{t.Fatal(changes,err)}
 if report,err:=EntryReports.Where(EntryReports.SiteID.Eq(2)).Take(ctx,tx);err!=nil||report.Label==nil||*report.Label!="updated"{t.Fatal(report,err)}
 if _,err:=Entries.UpdateCounters(ctx,tx,2,5,adapter.Add(Entries.SiteID,1));err==nil{t.Fatal("accepted counter on key")}
 day:=draft.Day.AddDate(0,0,1)
 counted,err:=Entries.UpdateCounters(ctx,tx,2,5,adapter.Add(Entries.Hits,2),adapter.TouchAt(Entries.Day,day))
 if err!=nil||counted.Hits!=2||!counted.Day.Equal(day)||counted.LockVersion!=changes[0].LockVersion+1{t.Fatal(counted,err)}
 match:=Entries.Where(Entries.SiteID.Eq(2), Entries.ID.Eq(5))
 deltas,err:=Entries.UpdateCountersWhere(ctx,tx,match,adapter.Add(Entries.Hits,-1))
 if err!=nil||len(deltas)!=1||deltas[0].Hits!=1||!Entries.IsPersisted(deltas[0]){t.Fatal(deltas,err)}
 touch:=adapter.TouchOptions[Entry]{Columns:adapter.Timestamps[Entry]{Entries.Day},Time:&draft.Day}
 if _,err:=Entries.Touch(ctx,tx,2,5,counted.LockVersion,touch);!errors.Is(err,adapter.ErrStale){t.Fatal(err)}
 touched,err:=Entries.Touch(ctx,tx,2,5,deltas[0].LockVersion,touch)
 if err!=nil||touched.LockVersion!=deltas[0].LockVersion+1||!touched.Day.Equal(draft.Day){t.Fatal(touched,err)}
 touch.Time=&day
 touchedRows,err:=Entries.TouchWhere(ctx,tx,match,touch)
 if err!=nil||len(touchedRows)!=1||!touchedRows[0].Day.Equal(day){t.Fatal(touchedRows,err)}
 // Advanced relation checks
 if _,err:=Entries.Destroy(ctx,tx,int64(2),int64(5),touchedRows[0].LockVersion);err!=nil{t.Fatal(err)}
 if n,err:=RemoveItems(ctx,tx,1);err!=nil||n!=1{t.Fatal(n,err)}
 if err:=rollback();err!=nil{t.Fatal(err)}
 if _,err:=FirstLabel(ctx,db);!errors.Is(err,noRows){t.Fatalf("rollback: %v",err)}
 if _,err:=InsertItem(ctx,db,3,"third");err!=nil{t.Fatal(err)}
 if err:=ClearItems(ctx,db);err!=nil{t.Fatal(err)}
 if rows,err:=ReadItems(ctx,db);err!=nil||len(rows)!=0{t.Fatal(rows,err)}
}`
	code := strings.Replace(test, "// Advanced relation checks", relationChecks, 1)
	if err := os.WriteFile(filepath.Join(dir, "query_test.go"), []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	src, err := target.Generate("models", tables, recordgen.Options{Queries: file, Associations: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"Create", "Find", "Update", "Destroy", "Touch"} {
		if !strings.Contains(string(src), "//go:noinline\nfunc (opsEntry) "+method+"(") {
			t.Fatalf("unexpected inlining policy for Entry.%s", method)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "records.gen.go"), src, 0600); err != nil {
		t.Fatal(err)
	}
	runGeneratedTest(t, "example.com/querytest", dir, "QUERY_TEST_URL="+url)
	checkQueryDriver(t, dir, target)
}

const relationChecks = `
 advanced:=adapter.RelationOf(match)
 if ok,err:=advanced.Contains(ctx,tx,touchedRows[0]);err!=nil||!ok{t.Fatal(ok,err)}
 entries,err:=advanced.FindMany(ctx,tx,Entries.Key(2,5))
 if err!=nil||len(entries)!=1||!Entries.IsPersisted(entries[0])||entries[0].LockVersion!=touchedRows[0].LockVersion{t.Fatal(entries,err)}
 if n,err:=advanced.Excluding(entries...).Count(ctx,tx);err!=nil||n!=0{t.Fatal(n,err)}
 if n,err:=adapter.RelationOf(match.Where(Entries.ID.Eq(8))).Count(ctx,tx);err!=nil||n!=0{t.Fatal("dropped filter",n,err)}
 page:=adapter.RelationOf(Items.Order(Items.ID.Desc()).Limit(1))
 if rows,err:=page.FirstN(ctx,tx,2);err!=nil||len(rows)!=1||rows[0].ID!=2||!Items.IsPersisted(rows[0]){t.Fatal("wrong page",rows,err)}
 if _,err:=adapter.RelationOf(EntryReports).Where(EntryReports.SiteID.Eq(2)).DeleteAll(ctx,tx);err==nil{t.Fatal("wrote through a view")}
`

// These generated modules live outside the checkout's dependency inventory.
// Inspect the models alone, excluding the drivers registered by query_test.go.
func checkQueryDriver(t *testing.T, dir string, target recordgen.Target) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", ".")
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "GOWORK=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("list generated imports: %v\n%s", err, out)
	}
	forbidden := "modernc.org/sqlite"
	if target == recordgen.SQLite {
		forbidden = "github.com/jackc/pgx"
	}
	for _, path := range strings.Fields(string(out)) {
		if path == forbidden || strings.HasPrefix(path, forbidden+"/") {
			t.Fatalf("%s generated models import %s", target, path)
		}
	}
}
