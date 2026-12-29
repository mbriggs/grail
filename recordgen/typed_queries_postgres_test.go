package recordgen_test

import (
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/querydescribe"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/recordgen"
	schemapg "github.com/mbriggs/grail/schema/pg"
)

func TestPostgresTypedQueries(t *testing.T) {
	db := testdb.Postgres(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, querySchema+`
CREATE TYPE mood AS ENUM ('ready','busy');
 CREATE DOMAIN item_number AS bigint;
 CREATE TABLE metrics(id bigint PRIMARY KEY, state mood NOT NULL DEFAULT 'ready', labels text[], document jsonb, span int4range, words tsvector, elapsed interval);
CREATE TABLE tickets(id uuid PRIMARY KEY);
INSERT INTO tickets VALUES('00000000-0000-0000-0000-00000000000a'),('00000000-0000-0000-0000-00000000000b');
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
SELECT '{[2,5)}'::int4multirange AS spans, NULL::int4multirange AS missing;
-- name: ticket :one
-- params: id string
-- result: id string, parent *string
SELECT @id::uuid AS id, NULL::uuid AS parent;
-- name: tickets :many
-- params: ids []string, skip *string
-- result: id string
SELECT id FROM tickets WHERE id=ANY(@ids) AND id IS DISTINCT FROM @skip ORDER BY id;
-- name: ticketSummary :one
-- params: ask TicketInput
-- into: TicketSummary
SELECT id, ARRAY[id] AS related FROM tickets WHERE id=@id;
-- name: nativeTicket :one
-- params: id
SELECT id FROM tickets WHERE id=@id; `, Describe: func(s string) (recordgen.Description, error) { return querydescribe.Postgres(ctx, conn.Conn(), s) }}
	tables, err := schemapg.Inspect(ctx, conn.Conn(), "public")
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
	for decl, got := range map[string]string{"-- params: id int64": "pgtype.UUID", "-- params: id []string": "pgtype.UUID", "-- params: id string\n-- result: id []byte": "pgtype.UUID"} {
		invalid.Text = "-- name: ticket :one\n" + decl + "\nSELECT id FROM tickets WHERE id=@id;"
		if _, genErr := recordgen.PostgreSQL.Generate("models", tables, recordgen.Options{Queries: invalid}); genErr == nil || !strings.Contains(genErr.Error(), got) {
			t.Errorf("%s: %v", decl, genErr)
		}
	}
	runTypedQueries(t, t.TempDir(), recordgen.PostgreSQL, tables, file, `
 native,err:=pgx.Connect(ctx,os.Getenv("QUERY_TEST_URL"))
 if err!=nil{t.Fatal(err)}
 defer native.Close(ctx)
 raw,err:=native.Begin(ctx)
 if err!=nil{t.Fatal(err)}
 rollback:=func()error{return raw.Rollback(ctx)}
 noRows:=sql.ErrNoRows`, `"os"; "database/sql"
 "strings"
 "github.com/jackc/pgx/v5"
 "github.com/jackc/pgx/v5/pgconn"
 "github.com/jackc/pgx/v5/pgtype"`, db.Config().ConnString())
}
