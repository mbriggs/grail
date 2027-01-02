import assert from "node:assert/strict"
import {method, pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit}=tools(app,run)
  const code=pick(chapter("jobs",21))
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

  // Rules, a batch and a job that saves its place.
  const send="domain/send_post_job.go", announce="domain/announce_post_job.go", sent="domain/post_sent_job.go", index="domain/index_posts_job.go"
  sh(code("PostSent post_id"))
  sh(code("job domain IndexPosts"))
  const handler2=(path,name)=>method(read(path),name,"Handler")
  edit(send,handler2(send,"SendPostJob"),code("refused :=")+"\n")
  edit(send,"Report: true}},","Report: true},\n"+code('"not-now"')+"\n},")
  imports(send,"net/textproto","time")
  const [result,queue,finished,finishedHandler]=code("type PostSentResult").split("\n\n")
  edit(sent,read(sent).match(/^const PostSentQueue.*$/m)[0],result+"\n\n"+queue)
  edit(sent,method(read(sent),"PostSentJob","Run"),finished+"\n")
  edit(sent,handler2(sent,"PostSentJob"),finishedHandler+"\n")
  imports(sent,"log/slog")
  for(const test of ["domain/post_sent_job_test.go","cmd/worker/domain_post_sent_job_test.go"])
    edit(test,"domain.PostSentArgs{PostID: 7}","domain.PostSentResult{Arguments: domain.PostSentArgs{PostID: 7}}")
  const [start,startHandler]=code("job.StartBatch").split("\n\n")
  edit(announce,method(read(announce),"AnnouncePostJob","Run"),start+"\n")
  edit(announce,handler2(announce,"AnnouncePostJob"),startHandler+"\n")
  const [walker,stub,walk,walkHandler]=code("job.RunCursor").split("\n\n")
  edit(index,read(index).match(/^\/\/ IndexPostsJob[^]*?^}\n/m)[0],walker+"\n\n"+stub+"\n")
  imports(index,"log/slog")
  edit(queues,read(queues).match(/^.*IndexPostsJob.*\n/m)[0],code("domain.LogIndex"))
  edit(index,method(read(index),"IndexPostsJob","Run"),walk+"\n")
  edit(index,handler2(index,"IndexPostsJob"),walkHandler+"\n")
  write("domain/index_posts_job_test.go",indexTest)
  write("domain/batch_test.go",batchTest)
  sh("gofmt -w domain cmd && bin/grail lint && go test -count=1 ./domain/... ./cmd/worker ./web")
  const env="export GRAIL_SQLITE_PATH=\"$PWD/db/development.sqlite3\"\n"
  sh(env+"grail jobs:failures domain-remind-author")
}

const indexTest=`package domain_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/domain/post"
	"example.com/blog/internal/testapp"
	"github.com/mbriggs/grail/job/jobtest"
)

func TestIndexPostsJob(t *testing.T) {
	ctx, db := t.Context(), testapp.Records(t)
	ada, err := domain.CreateUser(ctx, db, "ada@example.org", "a long password")
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for range 3 {
		p, err := post.Input{UserID: ada.ID, Title: "Herons", Body: "They are back."}.Save(ctx, db, 0)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, p.ID)
	}
	var indexed []int64
	down := errors.New("down")
	index := func(_ context.Context, p domain.Post) error {
		if len(indexed) == 2 && down != nil {
			return down
		}
		indexed = append(indexed, p.ID)
		return nil
	}
	if err := domain.IndexPostsQueue.Submit(ctx, db, domain.IndexPostsArgs{}); err != nil {
		t.Fatal(err)
	}
	poll, err := domain.IndexPostsJob{DB: db, Index: index}.Handler().Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := poll(ctx); !slices.Equal(indexed, ids[:2]) {
		t.Fatal(indexed, err)
	}
	down = nil
	jobtest.Idle(t, poll) // Five seconds later.
	jobtest.MakeDue(t, db, domain.IndexPostsQueue)
	jobtest.Work(t, poll)
	if !slices.Equal(indexed, ids) {
		t.Fatal(indexed)
	}
}
`

const batchTest=`package domain_test

import (
	"context"
	"fmt"
	"net/textproto"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/domain/post"
	"example.com/blog/internal/testapp"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/jobtest"
	"github.com/mbriggs/grail/mailer"
)

func TestBatch(t *testing.T) {
	ctx, db := t.Context(), testapp.Records(t)
	ada, err := domain.CreateUser(ctx, db, "ada@example.org", "a long password")
	if err != nil {
		t.Fatal(err)
	}
	p, err := post.Input{UserID: ada.ID, Title: "Herons", Body: "They are back."}.Save(ctx, db, 0)
	if err != nil {
		t.Fatal(err)
	}
	s := domain.Subscribers
	for _, email := range []string{"bo@example.org", "cy@example.org", "di@example.org"} {
		if _, err := s.Create(ctx, db, s.Email.Set(email), s.Token.Set(email)); err != nil {
			t.Fatal(err)
		}
	}
	if err := domain.AnnouncePostQueue.Submit(ctx, db, domain.AnnouncePostArgs{PostID: p.ID}); err != nil {
		t.Fatal(err)
	}
	announce, err := domain.AnnouncePostJob{DB: db}.Handler().Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	jobtest.Work(t, announce)
	calls := 0
	deliver := func(context.Context, mailer.Message) error {
		calls++
		switch calls {
		case 1:
			return job.NotApplied(fmt.Errorf("mail: %w", &textproto.Error{Code: 550}))
		case 2:
			return fmt.Errorf("nobody knows")
		case 3:
			return job.NotApplied(&textproto.Error{Code: 451})
		}
		return nil
	}
	mail := domain.PostMailer{Origin: "https://blog.example.org", From: "Blog <blog@example.org>"}
	send, err := domain.SendPostJob{DB: db, Mailer: mail, Deliver: deliver}.Handler().Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	sweep := func() {
		if _, err := (job.Dispatcher{}).SweepBatches(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		sweep()
		if len(jobtest.Waiting(t, db, domain.PostSentQueue)) != 0 {
			t.Fatal("finished early")
		}
		_, _ = send(ctx)
	}
	sweep()
	jobtest.Idle(t, send) // The one that got a 451 waits.
	if len(jobtest.Waiting(t, db, domain.PostSentQueue)) != 0 {
		t.Fatal("finished while a job waited")
	}
	jobtest.MakeDue(t, db, domain.SendPostQueue)
	jobtest.Work(t, send)
	sweep()
	if calls != 4 {
		t.Fatal("calls", calls)
	}
	done := jobtest.Waiting(t, db, domain.PostSentQueue)
	if len(done) != 1 || done[0].Value.Arguments.PostID != p.ID || done[0].Value.Total != 3 || done[0].Value.Failed != 1 {
		t.Fatalf("batch: %+v", done)
	}
}
`
