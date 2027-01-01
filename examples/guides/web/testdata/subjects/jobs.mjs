import assert from "node:assert/strict"
import {method, pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit}=tools(app,run)
  const code=pick(chapter("jobs",13))
  const remind="domain/remind_author_job.go", count="domain/count_posts_job.go", input="domain/post/input.go", queues="cmd/worker/queues.go"
  const imports=(path,...names)=>edit(path,"import (\n","import (\n"+names.map(name=>JSON.stringify(name)+"\n").join(""))

  sh(code("RemindAuthor post_id"))
  sh(code("CountPosts --every"))
  const generated=read(remind)
  const first=generated.indexOf("// RemindAuthorJob holds"), handler=generated.indexOf("// Handler also")
  assert.ok(first>0 && handler>first,"the generated job")
  write(remind,generated.slice(0,first)+code("func LogReminder")+"\n"+code("Attempts: 8"))
  imports(remind,"database/sql","errors","log/slog")
  edit(count,method(read(count),"CountPostsJob","Run"),code("published posts"))
  imports(count,"log/slog")
  const registered=read(queues).match(/^.*RemindAuthorJob.*\n/m)
  assert.ok(registered,"the worker's list")
  edit(queues,registered[0],code("domain.LogReminder"))
  const create=read(input).match(/^\tif id == 0 \{[^]*?^\t}\n/m)
  assert.ok(create,"the blog's save")
  edit(input,create[0],code("if id == 0"))
  imports(input,"time","github.com/mbriggs/grail/job")
  write("domain/remind_author_job_test.go",code("func TestRemindAuthorJob"))
  const [rate,take]=code("mailRate =").split("\n\n")
  write("domain/limits_test.go",`package domain_test

import (
	"context"
	"testing"
	"time"

	"example.com/blog/domain"
	"example.com/blog/internal/testapp"
	"github.com/mbriggs/grail/job"
)

${rate}

func takeMail(ctx context.Context, j domain.RemindAuthorJob) error {
	${take}	return nil
}

func TestMailRate(t *testing.T) {
	j := domain.RemindAuthorJob{DB: testapp.Records(t)}
	for range 50 {
		if err := takeMail(t.Context(), j); err != nil {
			t.Fatal(err)
		}
	}
	if takeMail(t.Context(), j) == nil {
		t.Fatal("the 51st went at once")
	}
}
`)
  sh("gofmt -w domain cmd && bin/grail lint && go test -count=1 ./domain/... ./cmd/worker ./web")
  const env="export GRAIL_SQLITE_PATH=\"$PWD/db/development.sqlite3\"\n"
  sh(env+"grail jobs:failures domain-remind-author")
}
