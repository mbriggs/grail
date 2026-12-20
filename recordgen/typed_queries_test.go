package recordgen_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/querydescribe"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/recordgen"
)

const querySchema = "CREATE TABLE items(id BIGINT PRIMARY KEY, label TEXT NOT NULL)"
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
-- name: FirstLabel :one
SELECT label FROM items ORDER BY id LIMIT 1;`

func TestSQLiteTypedQueries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "catalog.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(querySchema); err != nil {
		t.Fatal(err)
	}
	file := recordgen.QueryFile{Text: queryFile, Describe: func(s string) (recordgen.Description, error) { return querydescribe.SQLite(path, s) }}
	runTypedQueries(t, dir, recordgen.SQLite, file, `
 db,err:=sql.Open("sqlite","catalog.db")
 if err!=nil{t.Fatal(err)}
 defer db.Close()
 tx,err:=db.BeginTx(ctx,nil)
 if err!=nil{t.Fatal(err)}
 rollback:=tx.Rollback
 noRows:=sql.ErrNoRows`, `"database/sql"
 _ "modernc.org/sqlite"`, "")
}

func TestPostgresTypedQueries(t *testing.T) {
	db := testdb.Postgres(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, querySchema); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	text := strings.NewReplacer(":id", "$1", ":label", "$2").Replace(queryFile)
	file := recordgen.QueryFile{Text: text, Describe: func(s string) (recordgen.Description, error) { return querydescribe.Postgres(ctx, conn.Conn(), s) }}
	runTypedQueries(t, t.TempDir(), recordgen.PostgreSQL, file, `
 db,err:=pgx.Connect(ctx,os.Getenv("QUERY_TEST_URL"))
 if err!=nil{t.Fatal(err)}
 defer db.Close(ctx)
 tx,err:=db.Begin(ctx)
 if err!=nil{t.Fatal(err)}
 rollback:=func()error{return tx.Rollback(ctx)}
 noRows:=pgx.ErrNoRows`, `"os"
 "github.com/jackc/pgx/v5"`, db.Config().ConnString())
}

func runTypedQueries(t *testing.T, dir string, target recordgen.Target, file recordgen.QueryFile, setup, imports, url string) {
	t.Helper()
	src, err := target.SourceWithQueries("models", nil, file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "records.gen.go"), src, 0600); err != nil {
		t.Fatal(err)
	}
	test := `package models
import ("testing"; "errors"; ` + imports + `)
func TestQueries(t *testing.T){
 ctx:=t.Context()
 ` + setup + `
 for i,label:=range []string{"first","second"}{
 id,err:=InsertItem(ctx,tx,int64(i+1),label)
 if err!=nil||id!=int64(i+1){t.Fatal(id,err)}
 }
 rows,err:=ReadItems(ctx,tx)
 if err!=nil||len(rows)!=2||rows[0].ID!=1||rows[0].Label==nil||*rows[0].Label!="second"||rows[1].Label!=nil{t.Fatal(rows,err)}
 if n,err:=RemoveItems(ctx,tx,1);err!=nil||n!=1{t.Fatal(n,err)}
 if err:=rollback();err!=nil{t.Fatal(err)}
 if _,err:=FirstLabel(ctx,db);!errors.Is(err,noRows){t.Fatalf("rollback: %v",err)}
 if _,err:=InsertItem(ctx,db,3,"third");err!=nil{t.Fatal(err)}
 if err:=ClearItems(ctx,db);err!=nil{t.Fatal(err)}
 if rows,err:=ReadItems(ctx,db);err!=nil||len(rows)!=0{t.Fatal(rows,err)}
}`
	if err := os.WriteFile(filepath.Join(dir, "query_test.go"), []byte(test), 0600); err != nil {
		t.Fatal(err)
	}
	runGeneratedTest(t, "example.com/querytest", dir, "QUERY_TEST_URL="+url)
}
