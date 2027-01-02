import {execFileSync} from "node:child_process"
import {resolve} from "node:path"
import {pick, tools} from "./tools.mjs"

// A new PostgreSQL application on one of the databases that the walkthrough made.
export function postgresApp(dir,url,run) {
  const env={...process.env,DATABASE_URL:url,GRAIL_APP_TEST_URL:process.env.GUIDE_TEST_URL}
  const inApp=(cwd,script,more={})=>run(cwd,script,{...env,...more})
  run(resolve("../../.."),'grail new --source "$PWD" --module example.com/blog '+dir)
  return {...tools(dir,inApp,env),env,psql:text=>execFileSync("psql",["-XAtq",url,"-c",text],{encoding:"utf8"}).trim()}
}

export function check(app,{chapter,run}) {
  const code=pick(chapter("postgresql",12))
  if (!process.env.GRAIL_TEST_URL) return
  const {sh,write}=postgresApp(app+"-app",process.env.GUIDE_TALKS_URL,run)
  sh("grail generate scaffold Event name:string seats_left:integer lock_version:integer")
  write("db/migrate/20270102030000_create_talks.sql",[code("CREATE TABLE talks"),code("ADD COLUMN search"),
    "CREATE INDEX talks_on_tags ON talks USING gin (tags);",code("btree_gist"),
    "---- create above / drop below ----","DROP TABLE bookings;\nDROP TABLE talks;\n"].join("\n"))
  write("domain/queries.sql",code("RankTalks :many"))
  sh("grail db:migrate")
  write("domain/talks.go",`package domain

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/record"
)

${code("type TalkSettings")}
${code("func BookRoom")}
func Searches(ctx context.Context, db record.DB) ([]int64, error) {
	${code('Search("english", "heron')}	${code("both :=")}	${code("recorded :=")}	if err != nil {
		return nil, err
	}
	counts := []int64{int64(len(talks))}
	for _, q := range []record.Collection[Talk]{both, either, recorded, french, Talks.Where(Talks.Search.Search("english", "\\"gray heron"))} {
		//grail:ignore query-in-loop Each one is a different query.
		n, err := q.Count(ctx, db)
		if err != nil {
			return nil, err
		}
		counts = append(counts, n)
	}
	return counts, nil
}
`)
  write("internal/boot/replica.go",`package boot

import (
	"context"
	"errors"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"
)

${code("func Replica")}`)
  write("domain/talks_test.go",`package domain_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"example.com/blog/domain"
	"example.com/blog/internal/boot"
	"example.com/blog/internal/testapp"
)

func TestTalks(t *testing.T) {
	ctx, pool := t.Context(), testapp.Database(t)
	db := boot.Wrap(pool)
	k := domain.Talks
	a, err := k.Create(ctx, db, k.Title.Set("Herons"), k.Body.Set("The gray herons are flying."), k.Tags.Set([]string{"birds", "water"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Create(ctx, db, k.Title.Set("Pond"), k.Body.Set("A heron in the zoo."), k.Tags.Set([]string{"water"})); err != nil {
		t.Fatal(err)
	}
	if err := domain.SetTalkSettings(ctx, db, a.ID, domain.TalkSettings{Recorded: true, Language: "fr"}); err != nil {
		t.Fatal(err)
	}
	if got, err := domain.Searches(ctx, db); err != nil || !slices.Equal(got, []int64{1, 1, 2, 1, 1, 1}) {
		t.Fatal(got, err)
	}
	if got, err := domain.RankTalks(ctx, db, "heron"); err != nil || len(got) != 2 || got[0].Title != "Herons" {
		t.Fatal(got, err)
	}
	var plan string
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SET enable_seqscan = off"); err != nil {
		t.Fatal(err)
	}
	text, args, err := k.Where(k.Search.Search("english", "heron")).SQL()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := conn.Query(ctx, "EXPLAIN "+text, args...)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan += line + "\\n"
	}
	if rows.Err() != nil || !strings.Contains(plan, "talks_on_search") {
		t.Error(plan, rows.Err())
	}
	at := time.Now()
	for i, want := range []error{nil, domain.ErrRoomTaken, nil} {
		from := at.Add([]time.Duration{0, 30 * time.Minute, time.Hour}[i])
		if _, err := domain.BookRoom(ctx, db, "Blue", from, from.Add(time.Hour)); !errors.Is(err, want) {
			t.Fatal(i, err)
		}
	}
	t.Setenv("REPLICA_URL", pool.Config().ConnString())
	replica, err := boot.Replica(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer replica.Close()
	if n, err := k.Count(ctx, boot.Wrap(replica)); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if _, err := k.Create(ctx, boot.Wrap(replica), k.Title.Set("No"), k.Body.Set("No")); err == nil {
		t.Fatal("the replica took a write")
	}
}
`)
  // What the guide to transactions says about locks, which SQLite doesn't have.
  write("domain/locks_test.go",`package domain_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/internal/boot"
	"example.com/blog/internal/testapp"
	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestPostgres(t *testing.T) {
	ctx, pool := t.Context(), testapp.Database(t)
	db := boot.Wrap(pool)
	e := domain.Events
	a, err := e.Create(ctx, db, e.Name.Set("a"), e.SeatsLeft.Set(1))
	b, err2 := e.Create(ctx, db, e.Name.Set("b"), e.SeatsLeft.Set(1))
	if err != nil || err2 != nil {
		t.Fatal(err, err2)
	}
	lock := func(ctx context.Context, tx record.Tx, id int64) error {
		_, err := e.Where(e.ID.Eq(id)).ForUpdate().Take(ctx, tx)
		return err
	}
	// A held row: NoWait fails, SkipLocked leaves it out, a plain read goes on.
	err = db.Transaction(ctx, func(tx record.Tx) error {
		if err := lock(ctx, tx, a.ID); err != nil {
			return err
		}
		return db.Transaction(ctx, func(other record.Tx) error {
			free, err := e.ForUpdate().SkipLocked().All(ctx, other)
			if err != nil || len(free) != 1 || free[0].ID != b.ID {
				t.Error(free, err)
			}
			if _, err := e.Find(ctx, other, a.ID); err != nil {
				t.Error(err)
			}
			if err := other.Transaction(ctx, func(inner record.Tx) error {
				_, err := e.Where(e.ID.Eq(a.ID)).ForUpdate().NoWait().Take(ctx, inner)
				return err
			}); err == nil {
				t.Error("NoWait waited")
			}
			_, err = e.Count(ctx, other) // The savepoint saved this transaction.
			return err
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	// Two that lock in opposite orders.
	held, done := make(chan struct{}, 2), make(chan error, 2)
	go_ := make(chan struct{})
	for _, ids := range [][2]int64{{a.ID, b.ID}, {b.ID, a.ID}} {
		go func() {
			done <- db.Transaction(ctx, func(tx record.Tx) error {
				if err := lock(ctx, tx, ids[0]); err != nil {
					return err
				}
				held <- struct{}{}
				<-go_
				return lock(ctx, tx, ids[1])
			})
		}()
	}
	<-held
	<-held
	close(go_)
	first, second := <-done, <-done
	if (first == nil) == (second == nil) || !record.IsRetryable(errors.Join(first, second)) && !record.IsRetryable(first) && !record.IsRetryable(second) {
		t.Fatal(first, second)
	}
	// The last seat, for eight people at once.
	var sold atomic.Int64
	out := make(chan error, 8)
	for range 8 {
		go func() {
			out <- db.Transaction(ctx, func(tx record.Tx) error {
				rows, err := e.UpdateCountersWhere(ctx, tx, e.Where(e.ID.Eq(a.ID), e.SeatsLeft.Gt(0)), record.Add(e.SeatsLeft, -1))
				sold.Add(int64(len(rows)))
				return err
			})
		}()
	}
	for range 8 {
		if err := <-out; err != nil {
			t.Fatal(err)
		}
	}
	if sold.Load() != 1 {
		t.Fatal(sold.Load())
	}
	// A snapshot doesn't see what others add.
	_, err = pg.Transaction(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(raw pgx.Tx) (int64, error) {
		tx := pg.Wrap(raw)
		before, err := e.Count(ctx, tx)
		if err != nil {
			return 0, err
		}
		if _, err := e.Create(ctx, db, e.Name.Set("c"), e.SeatsLeft.Set(1)); err != nil {
			return 0, err
		}
		after, err := e.Count(ctx, tx)
		if before != after {
			t.Error(before, after)
		}
		return after, err
	})
	if err != nil {
		t.Fatal(err)
	}
}
`)
  sh("gofmt -w domain internal && grail lint && go vet ./... && go test -count=1 -v ./domain -run '^(TestTalks|TestPostgres)$'")
}
