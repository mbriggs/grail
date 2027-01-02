import assert from "node:assert/strict"
import {postgresApp} from "./postgresql.mjs"
import {pick, tools} from "./tools.mjs"

export async function check(app,{chapter,run,withServer}) {
  const {sh,sql,write,fails}=tools(app,run)
  const code=pick(chapter("backup",8))
  const copied=name=>"sqlite3 "+name+" 'SELECT count(*) FROM posts'"
  sql("INSERT INTO posts(title,body,created_at,updated_at) VALUES('Herons','Two.','2027-01-01 00:00:00','2027-01-01 00:00:00')")
  sh(code("db:backup \"backups/$(date"))
  sh("mv backups/*.sqlite3 backups/old.sqlite3 && grail db:backup --sqlite backups/old.sqlite3 tmp/first.sqlite3 && test \"$("+copied("tmp/first.sqlite3")+")\" = "+sql("SELECT count(*) FROM posts"))
  fails("grail db:backup tmp/first.sqlite3","exist")
  sh(code("db:backup --sqlite backups/old.sqlite3 tmp/restored.sqlite3").split("\n")[0])

  // A copy of production says so until somebody relabels it.
  sh("sqlite3 tmp/restored.sqlite3 \"UPDATE grail_metadata SET value='production' WHERE key='environment'\"")
  fails('GRAIL_SQLITE_PATH="$PWD/tmp/restored.sqlite3" grail db:check && GRAIL_SQLITE_PATH="$PWD/tmp/restored.sqlite3" GRAIL_ENV=development go run ./cmd/worker check',"environment")
  sh(code("UPDATE grail_metadata"))
  sh('GRAIL_SQLITE_PATH="$PWD/tmp/restored.sqlite3" go run ./cmd/worker check')

  // Two jobs are waiting in the copy. Clearing the queue leaves the original alone.
  write("cmd/enqueue/main.go",`package main

import (
	"context"

	"example.com/blog/domain"
	"example.com/blog/internal/boot"
)

func main() {
	pool, err := boot.Database(context.Background())
	if err == nil {
		for id := range int64(2) {
			if err = domain.SendPostQueue.Submit(context.Background(), boot.Wrap(pool), domain.SendPostArgs{PostID: 1, SubscriberID: id + 1}); err != nil {
				break
			}
		}
	}
	if err != nil {
		panic(err)
	}
}
`)
  sh("go run ./cmd/enqueue")
  sh("grail db:backup tmp/jobs.sqlite3")
  const jobs=code("jobs:clear-ready")
  const before=run(app,"GRAIL_SQLITE_PATH=\"$PWD/tmp/jobs.sqlite3\" grail jobs:status domain-send-post")
  const after=run(app,"export GRAIL_SQLITE_PATH=\"$PWD/tmp/jobs.sqlite3\"\n"+jobs+"grail jobs:status domain-send-post")
  const ready=text=>text.match(/ready\D*(\d+)/gi)?.at(-1)
  assert.match(ready(before) ?? before,/2$/)
  assert.match(ready(after) ?? after,/0$/)
  assert.match(ready(run(app,"grail jobs:status domain-send-post")),/2$/)
  if (process.env.GRAIL_TEST_URL) await restorePostgres(app,code,run,withServer)
}

async function restorePostgres(app,code,run,withServer) {
  const pg=postgresApp(app+"-pg",process.env.GUIDE_DEV_URL,run)
  pg.sh("grail generate scaffold Post title:string body:text && grail db:migrate")
  pg.psql("INSERT INTO posts(title,body,created_at,updated_at) VALUES('Herons','Two.',now(),now())")
  pg.sh(code("pg_dump"))
  pg.psql("DELETE FROM posts")
  const script=code("pg_restore").replace("postgres:///blog_restored",'"$GUIDE_RESTORE_URL"')
  assert.ok(script.includes("GUIDE_RESTORE_URL") && script.endsWith("grail server\n"))
  await withServer(script.replace(/grail server\n$/,"exec grail server"),async address=>{
    assert.match(await (await fetch(address+"/posts")).text(),/Herons/)
  },app+"-pg",pg.env)
  assert.equal(pg.psql("SELECT count(*) FROM posts"),"0")
  // A second restore must not add to the first.
  pg.fails(script.replace(/grail server\n$/,""),"already exists")
  pg.sh('test "$(psql -XAtq "$GUIDE_RESTORE_URL" -c \'SELECT count(*) FROM posts\')" = 1')
}
