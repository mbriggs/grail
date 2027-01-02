# Background jobs

Do slow work after the page has been sent, and try again when it fails.

A job is work that you write down now and do later. The visitor gets an answer right away, and a second program, the worker, does the rest and tries again when something fails.

The examples use the [finished blog](/guides/blog-subscribers), which already sends its emails this way.

## Decide what belongs in a job {#why}

Use a job for work that’s slow, that depends on somebody else’s server, or that should happen at a certain time. Sending email is all three. Saving a post is none of them, and the author wants to know right away whether it worked.

Jobs are stored in your application’s own database. You don’t need another service for them.

## Write a job {#write}

Say you want to remind authors of drafts they forgot.

```bash
grail generate job domain RemindAuthor post_id:bigint
```

This writes the job, its test and a line in `cmd/worker/queues.go` that tells the worker about it. If your application has no worker yet, you get one, and need to run `grail db:prepare` once.

Open `domain/remind_author_job.go`. `RemindAuthorArgs` is what gets written down, here the ID of a post. `Run` does the work. Replace the struct and `Run`, and import `database/sql`, `errors` and `log/slog`.

```go
// RemindAuthorJob tells an author about a draft they forgot.
type RemindAuthorJob struct {
	DB     record.DB
	Remind func(context.Context, Post) error
}

// LogReminder stands in for an email while you try the job.
func LogReminder(ctx context.Context, post Post) error {
	slog.InfoContext(ctx, "draft is waiting", "post", post.ID)
	return nil
}

func (j RemindAuthorJob) Run(ctx context.Context, id int64, args RemindAuthorArgs) error {
	post, err := Posts.Find(ctx, j.DB, args.PostID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // The author deleted it.
	}
	if err != nil {
		return err
	}
	if post.PublishedAt != nil {
		return nil
	}
	return j.Remind(ctx, post)
}
```

The job gets everything it needs from its fields, so a test can pass something else. In `cmd/worker/queues.go`, set the new one.

```go
runtime.Handlers = append(runtime.Handlers, domain.RemindAuthorJob{DB: db, Remind: domain.LogReminder}.Handler())
```

To send a real email instead, do as the blog’s [`SendPostJob`](/guides/blog-subscribers#jobs) does.

Keep IDs in a job, not whole records. A job can wait for a week, and by then the post has changed. Look it up when the job runs, and check that the work still makes sense.

## Queue it with the change {#queue}

In `domain/post/input.go`, replace the lines in `Save` that handle a new post. Import `time` and `github.com/mbriggs/grail/job`.

```go
if id == 0 {
	return record.Transaction(ctx, db, func(tx record.Tx) (domain.Post, error) {
		row, err := domain.Posts.Save(ctx, tx, in.apply(domain.Posts.New()))
		if err != nil {
			return domain.Post{}, err
		}
		week := job.Options{At: time.Now().AddDate(0, 0, 7)}
		return row, domain.RemindAuthorQueue.EnqueueWith(ctx, tx, domain.RemindAuthorArgs{PostID: row.ID}, week)
	})
}
```

The post and its job are saved together or not at all. If the job were queued after the post, a crash in between would lose it. If it were queued before, the worker could look for a post that isn’t there.

`At` is the earliest moment the job may start. Without options, use `Enqueue(ctx, tx, args)`. When there’s nothing to save along with the job, `Submit(ctx, db, args)` queues it by itself.

## Run the worker {#worker}

```bash
grail server --worker ./cmd/worker
```

This runs the web server and the worker together and restarts both when you change the code. Without the worker, jobs wait in the database until one starts. In production the worker is a program of its own, and you can run several. A job goes to one of them.

A worker runs one job at a time. If your jobs mostly wait for other servers, let it run more, with `runtime.Worker.Concurrency = 5` in `queues.go`.

## Run a job on a schedule {#schedule}

```bash
grail generate job domain CountPosts --every "0 7 * * * America/Toronto"
```

The five fields are minute, hour, day, month and weekday, so this one runs every day at seven in Toronto, in summer and winter. Without a time zone it’s UTC. `@hourly` and `@every 30s` work too. In `domain/count_posts_job.go`, import `log/slog` and replace `Run`.

```go
func (j CountPostsJob) Run(ctx context.Context, id int64, args CountPostsArgs) error {
	n, err := Posts.Where(Posts.PublishedAt.IsNotNull()).Count(ctx, j.DB)
	if err != nil {
		return err
	}
	slog.InfoContext(ctx, "published posts", "count", n)
	return nil
}
```

The worker holds the schedule, so you don’t need `cron`. Several workers queue each run only once. If a run is still going when the next is due, that one is skipped. If no worker was running at seven, the job runs when one starts, and only once even if it missed a week. Set [`Scheduler.CatchUp`](https://github.com/mbriggs/grail/blob/main/job/README.md#recurring-tasks) to run every one it missed.

## Plan for failure {#failures}

Return an error and the job runs again later. It starts from the top, after about 3, 18, 83 and 258 seconds. After the fifth attempt it’s reported as an error and set aside, and waits for you. That survives a mail server that’s away for a few minutes.

Return nil when there’s nothing left to do, as `Run` does for a deleted post. Otherwise the job fails five times over something that won’t change.

If five attempts aren’t right for a job, say so in `Handler`.

```go
func (j RemindAuthorJob) Handler() job.Handler {
	return job.Runner[RemindAuthorArgs]{Queue: RemindAuthorQueue, Attempts: 8}.Handle(j.Run)
}
```

`Runner` also takes [rules](https://github.com/mbriggs/grail/blob/main/job/README.md#retry-and-discard-rules) for single kinds of errors, such as dropping a job that can never work, and a function to call when a job gives up. If a service tells you when to come back, return `job.WaitUntil(then, err)`, which doesn’t use up an attempt.

To see what was set aside and try it again, run these. On SQLite, first set `GRAIL_SQLITE_PATH` to the full path of the database.

```bash
grail jobs:failures domain-remind-author
grail jobs:retry domain-remind-author failure-4-1
```

The second takes the ID that the first printed. `jobs:discard` deletes the job instead.

## Expect it to run twice {#twice}

A worker can stop after the work is done and before it says so. Then the job runs again. Choose for each job what that should mean.

| The job | What to do |
| --- | --- |
| Gives the same result every time, such as setting a count | Nothing |
| Changes your database | Use `HandleTx`, as below |
| Calls somebody else, such as a mail server | Wrap the call in `job.Once` |

`HandleTx` gives `Run` a transaction. What you change with `tx` is saved together with the note that the job is done, or not at all. Changes through `j.DB` aren’t part of it. Don’t call other servers in there, since it holds up the database.

```go
func (j CountPostsJob) Run(ctx context.Context, tx record.Tx, id int64, args CountPostsArgs) error
```

`Once` is for the calls.

```go
key := fmt.Sprintf("post-%d-subscriber-%d", post.ID, to.ID)
return job.Once(ctx, j.DB, key, func(ctx context.Context) error {
	return j.Deliver(ctx, message)
})
```

`Once` writes the key down before the call. If it finds the key again, it doesn’t call. Name the effect in the key, not the job.

If the call returns an error, `Once` can’t know whether it arrived. It doesn’t guess. The job is set aside at once, without another attempt, and `grail jobs:effects` [lists it for you](/guides/blog-subscribers#failure). So at most once can mean never, until you look. When you’re sure that nothing happened, for example because the server refused the request, return `job.NotApplied(err)`. Then the job tries again as usual. Grail’s own mail delivery does that for you.

If the other service can recognize a repeated request by a key you send, use that and leave out `Once`.

## Hold jobs back {#limits}

With several workers, jobs run side by side and not always in order. These options go with `EnqueueWith`.

| You want | Set |
| --- | --- |
| One job at a time for each post | `Concurrency: job.Concurrency{Key: fmt.Sprintf("post-%d", id)}` |
| One job for many changes in a row | The same, with `OnConflict: job.DiscardIfWaiting`. It can’t be combined with `At` or `StartWithin`. |
| No late start, such as for a sign-in code | `StartWithin: 10 * time.Minute` |
| An urgent job first | `Priority: -1`, since lower numbers go first |

If a service allows only so many calls, declare a limit that all workers share. Ask it at the start of the job.

```go
var mailRate = job.Rate{Name: "mail", Max: 50, Per: time.Minute}

if err := mailRate.Take(ctx, j.DB); err != nil {
	return err
}
```

With no room left, the job waits for its turn. That isn’t a failure. After a quiet time, up to 50 can go at once while new room keeps coming, so a busy minute can see 100. If the service counts strictly, set a little less than half of what it allows. Ask before `Once`, and not in `HandleTx`.

## Split long work {#long}

A job that writes to 10,000 people starts again from the first one if the worker stops. Let one job queue many small ones, as `AnnouncePostJob` does in the blog. Then one bad address holds up nobody else.

To do something when all of them are finished, [use a batch](https://github.com/mbriggs/grail/blob/main/job/README.md#job-batches). A job that can’t be split, such as a long import, can [save its place](https://github.com/mbriggs/grail/blob/main/job/README.md#resumable-jobs) and go on from there.

When you deploy, the worker stops taking jobs and gives the running ones 30 seconds. Then their `ctx` ends. Pass it to every call you make, so that the job stops and can start again with the next worker. A job that ignores it holds up the deploy until something kills the worker.

## Change a job that’s in use {#change}

Jobs written by the old version are still waiting when the new one starts. Don’t rename a queue or a field in the arguments while that’s so. Add a new field next to the old one, and treat an empty value as “written before this existed”.

## Test it {#test}

Your tests run without a worker. Replace the generated test in `domain/remind_author_job_test.go`.

```go
package domain_test

import (
	"context"
	"slices"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/domain/post"
	"example.com/blog/internal/testapp"
	"github.com/mbriggs/grail/job/jobtest"
)

func TestRemindAuthorJob(t *testing.T) {
	ctx, db := t.Context(), testapp.Records(t)
	ada, err := domain.CreateUser(ctx, db, "ada@example.org", "a long password")
	if err != nil {
		t.Fatal(err)
	}
	draft, err := post.Input{UserID: ada.ID, Title: "Herons", Body: "They are back."}.Save(ctx, db, 0)
	if err != nil {
		t.Fatal(err)
	}
	var reminded []int64
	remind := func(_ context.Context, p domain.Post) error {
		reminded = append(reminded, p.ID)
		return nil
	}
	poll, err := domain.RemindAuthorJob{DB: db, Remind: remind}.Handler().Poll(db)
	if err != nil {
		t.Fatal(err)
	}

	jobtest.Idle(t, poll) // It isn't due for a week.
	if waiting := jobtest.Waiting(t, db, domain.RemindAuthorQueue); len(waiting) != 1 || waiting[0].Value.PostID != draft.ID {
		t.Fatalf("waiting: %+v", waiting)
	}
	jobtest.MakeDue(t, db, domain.RemindAuthorQueue)
	jobtest.Work(t, poll)
	if !slices.Equal(reminded, []int64{draft.ID}) {
		t.Fatalf("reminded about %v", reminded)
	}
}
```

`MakeDue` skips the week, and `Work` runs one job. Add one more test like it, for a post that was published in the meantime. [Testing](/guides/testing#jobs) has more.

## Keep an eye on it {#watch}

| Command | Shows |
| --- | --- |
| `grail jobs:queues` | Your queues |
| `grail jobs:status domain-send-post` | How many jobs wait, run and failed |
| `grail jobs:failures domain-send-post` | The jobs that were set aside, and why |
| `grail jobs:processes` | The workers that are running |
| `grail jobs:recurring` | The schedule |
| `grail jobs:effects` | Calls that nobody can say the outcome of |

`grail jobs:pause` stops a queue while you fix something, and `jobs:resume` starts it again. Jobs keep coming in and wait. Look at the failures now and then. A queue that nobody watches fails in silence.

## Where to go next {#next}

[Email your readers](/guides/blog-subscribers) builds a job step by step. The [job package](https://github.com/mbriggs/grail/blob/main/job/README.md) describes every option.
