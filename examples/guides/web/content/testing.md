# Testing

Check rules, pages and jobs with ordinary Go tests.

Grail’s tests are ordinary Go tests. Each one starts with an empty database, so it can change whatever it likes, and you can run them all after every change.

The examples use the [finished blog](/guides/blog-subscribers). Its generators wrote the first tests for you.

## Run the tests {#run}

```bash
go test ./...
go test ./web -run TestPosts -v
```

The first line runs everything. Go remembers the packages that passed and only repeats those whose code has changed. The second runs the tests in `web` whose names match, and shows what they log.

## Choose what to test {#choose}

| You want to know | Write |
| --- | --- |
| Does this rule hold? | A test in `domain`, without any pages |
| Does this page answer, and to the right people? | A request test in `web` |
| Does this work for somebody clicking through it? | A browser test |

Start from the top of the table. Tests in `domain` are short and quick, and they point straight at the mistake. Browser tests take seconds each, so keep them for what only a browser can show.

Test what would hurt if it broke, such as who can see what, what gets saved and what can’t be undone. There’s little point in testing that Grail can store a title.

## Test a rule {#rules}

Save this as `domain/post/input_test.go`.

```go
package post_test

import (
	"testing"

	"example.com/blog/domain"
	"example.com/blog/domain/post"
	"example.com/blog/internal/testapp"
)

func TestInput(t *testing.T) {
	ctx, db := t.Context(), testapp.Records(t)
	ada, err := domain.CreateUser(ctx, db, "ada@example.org", "a long password")
	if err != nil {
		t.Fatal(err)
	}

	for _, in := range []post.Input{{Title: "Herons"}, {Body: "They are back."}} {
		in.UserID = ada.ID
		if _, err := in.Save(ctx, db, 0); err == nil {
			t.Errorf("saved %+v", in)
		}
	}
	if n, err := domain.Posts.Count(ctx, db); err != nil || n != 0 {
		t.Fatal(n, err)
	}

	in := post.Input{UserID: ada.ID, Title: "Herons", Body: "They are back."}
	saved, err := in.Save(ctx, db, 0)
	if err != nil {
		t.Fatal(err)
	}
	if saved.PublishedAt != nil {
		t.Error("a new post should be a draft")
	}
}
```

`testapp.Records(t)` returns an empty database with all your tables. Nobody else uses it, and it’s gone after the test. Call it once per test and pass it on, because a second call returns another database.

## Make the data you need {#data}

Create records in the test that needs them, so that a reader sees everything in one place. When several tests repeat the same lines, move them to a function. `signedIn`, in `web/authors_test.go`, is one. Start such a function with `t.Helper()`, and a failure shows the line that called it.

Call your own code, such as `post.Input.Save`, rather than writing rows directly. Then tests can’t start from data that the application would never produce. Write directly when you need a state that takes time to reach. This post is a year old.

```go
old, err := domain.Posts.Create(ctx, db,
	domain.Posts.Title.Set("Herons"), domain.Posts.Body.Set("They are back."),
	domain.Posts.PublishedAt.Set(time.Now().AddDate(-1, 0, 0)))
```

## Test a page {#pages}

A request test calls the whole application without a network, including its filters and templates. Save this as `web/edit_test.go`.

```go
package web_test

import (
	"net/url"
	"testing"

	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestEditPost(t *testing.T) {
	db := requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	reader := webtest.New(t, handler, "https://blog.example")
	ada := signedIn(t, db, reader, "ada@example.org")

	post := url.Values{"post[title]": {"Herons"}, "post[body]": {"They are back."}}
	path := ada.Submit("/posts/new", "/posts", post, 303).Header().Get("Location")
	webtest.AssertText(t, ada.Get(path, 200), "Herons")

	rejected := ada.Submit(path+"/edit", path, url.Values{"post[title]": {""}, "post[body]": {"Four now."}}, 422)
	webtest.AssertText(t, rejected, "Title is required.")
	webtest.AssertValue(t, rejected, "post[body]", "Four now.")
	webtest.AssertText(t, ada.Get(path, 200), "They are back.")

	edit := path + "/edit"
	webtest.AssertRedirect(t, reader.Get(edit, 302), "/session/new?return_to="+url.QueryEscape(edit))
}
```

`ada` and `reader` are two browsers. Each keeps its own cookies.

- `Get` opens a page and checks its status.
- `Submit` opens the first address, fills in the form that goes to the second, and sends it. Fields you leave out keep what the page put in them. If the page has no such form, the test fails.
- `Press` clicks a button by its label, as in `ada.Press(path, "Publish", nil, 303)`.

- `SubmitFrom` answers a page the test already has, such as a rejected form.

None of them follows a redirect, so you can check where it leads. 303 follows a form that worked, 422 comes back with the mistakes, and 404 hides what a visitor may not see.

`AssertText` compares the whole text between two tags. In `Signed in as ada@example.org`, looking for just the address fails.

For every page that isn’t public, test somebody who may see it and somebody who may not. [Try to break in](/guides/blog-authors#test) shows how.

An attacker isn’t bound to your form. To send what the page doesn’t offer, start from its values, change them and use `Post`. Add this to the end of `TestEditPost`.

```go
ben := signedIn(t, db, reader, "ben@example.org")
form := ben.FormValues(ben.Get("/posts/new", 200), "/posts", post)
form.Set("_method", "PATCH")
ben.Post(path, form, 404)
```

Ben sends his own form to Ada’s post. Use a form of the same visitor, because every form carries a token that belongs to their session. With a missing or foreign token, the answer is 403 before your own check even runs, and the test proves nothing about it.

For other kinds of requests, [webtest](https://pkg.go.dev/github.com/mbriggs/grail/web/webtest) has more.

| To test | Use |
| --- | --- |
| An upload | `webtest.Multipart` |
| JSON, or a header of your own | `httptest.NewRequest` with `reader.Do` |
| That every link, form and button on a page leads somewhere | `reader.AssertRoutes` |

## Test a job {#jobs}

No worker runs during a test. Check that the job was queued, run it yourself, and look at what it did. Save this as `web/publish_test.go`.

```go
package web_test

import (
	"net/url"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/internal/testapp"
	"example.com/blog/web"
	"github.com/mbriggs/grail/job/jobtest"
	"github.com/mbriggs/grail/web/webtest"
)

func TestPublish(t *testing.T) {
	ctx, db := t.Context(), testapp.Records(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	ada := signedIn(t, db, webtest.New(t, handler, "https://blog.example"), "ada@example.org")
	s := domain.Subscribers
	cy, err := s.Create(ctx, db, s.Email.Set("cy@example.org"), s.Token.Set("cy"))
	if err != nil {
		t.Fatal(err)
	}

	post := url.Values{"post[title]": {"Herons"}, "post[body]": {"They are back."}}
	path := ada.Submit("/posts/new", "/posts", post, 303).Header().Get("Location")
	ada.Press(path, "Publish", nil, 303)

	poll, err := domain.AnnouncePostJob{DB: db}.Handler().Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	jobtest.Work(t, poll)
	jobtest.Idle(t, poll)

	emails := jobtest.Waiting(t, db, domain.SendPostQueue)
	if len(emails) != 1 || emails[0].Value.SubscriberID != cy.ID {
		t.Fatalf("emails waiting: %+v", emails)
	}
}
```

`Work` runs one job and fails if there’s none or it returns an error. `Idle` fails if there’s another one ready. Neither knows what your job should do, so check that yourself, here with the one email for Cy. To test a second attempt, call `poll`, check its error, and then `jobtest.MakeDue`, which skips the wait.

Use `testapp.Records` when a test runs jobs. On PostgreSQL, `requestDB` keeps the whole test in one transaction that it takes back at the end, and a job can’t work in there.

For email, give the job a function that keeps the message instead of sending it. [The blog’s subscriber test](/guides/blog-subscribers#test) does that.

## Stand in for another service {#services}

Don’t call a real service from a test. It makes the test slow, and it fails when the service does. Start an `httptest.NewServer` that answers as the service would, and give your code its address. That only works if the address is a setting, such as a field on the job. Let the server answer with a 500 once too, because sooner or later the real one will.

## Test time {#time}

Never wait in a test. Change what’s stored instead. To see what an expired session does, set `ExpiresAt` to an hour ago. In your own functions, take the current time as an argument, so that a test can pass any moment it likes.

## Click through it {#browser}

A browser test runs your scripts, your live updates and the worker. The blog has had them since its [live comments](/guides/blog-live). Elsewhere, set them up once.

```bash
grail generate browser
npm --prefix browser install
npm --prefix browser exec playwright install chromium
```

Save this as `browser/edit.spec.ts`.

```js
import { expect, test } from "./app"

test("an author corrects a post", async ({ page }) => {
  await page.goto("/posts/new")
  await page.getByLabel("Title").fill("Hernos")
  await page.getByLabel("Body").fill("They are back.")
  await page.getByRole("button", { name: "Save post" }).click()
  await page.getByRole("link", { name: "Edit post" }).click()
  await page.getByLabel("Title").fill("Herons")
  await page.getByRole("button", { name: "Save post" }).click()
  await expect(page.getByRole("heading", { name: "Herons" })).toBeVisible()
})
```

```bash
bin/browser edit
```

Every test starts signed in, with a database of its own. For a guest, put `test.use({ signedIn: false })` at the top of the file. To give every test some records, add them to `seed` in `browser/browser_test.go`. The same file holds the settings your application gets, since it doesn’t see those of your shell. Find things by what a visitor sees, such as a label or a button’s name. Then the test survives a new design, and it tells you when a label is missing. `expect` waits a few seconds for the page to catch up, so you don’t have to.

A test also fails if a script on the page throws an error or the application answers with a 500. It then leaves a screenshot, the logs and a trace in `browser/results`. The trace shows the page at every step, and the output says how to open it. `bin/browser edit --headed` lets you watch. `bin/browser` alone runs them all, and `go test ./...` leaves them out. [The browser test README](https://github.com/mbriggs/grail/blob/main/web/browsertest/README.md) explains more.

## When a test fails {#failures}

Read the first failure first. The others often follow from it. If you don’t believe it, log what you got with `t.Log(page.Body.String())` and run that one test with `-v`.

A test that fails only now and then usually depends on time, on the order of rows without an `Order`, or on something shared between tests. `go test ./web -run TestPosts -count=20` repeats it. `go test -race ./...` finds code that uses the same variable from two places at once.

When you fix a mistake, write the test first and watch it fail. Otherwise you don’t know whether it would have caught it.

If the tests get slow, add `t.Parallel()` at the start of those that share nothing. It doesn’t work in a test that calls `t.Setenv`.

## Use PostgreSQL {#postgresql}

An application on PostgreSQL needs a server for its tests. Set `GRAIL_APP_TEST_URL` to a database that holds nothing else, never the one you develop with, and prepare it after each migration.

```bash
DATABASE_URL="$GRAIL_APP_TEST_URL" grail db:prepare
```

Request tests run inside a transaction that’s rolled back at the end. `testapp.Records` makes a separate database instead, so its user needs permission to create them. Without the setting, `requestDB` returns nil and your tests fail or are skipped.

## Run them before you merge {#checks}

```bash
grail db:prepare
grail db:generate --check
grail lint
grail fmt --check .
go test -count=1 ./...
bin/browser
```

`-count=1` runs every test again. Run the same lines on whatever machine checks your changes. The first line makes a database there, and the second fails if the Go code no longer matches it.

## Where to go next {#next}

[Do work in the background](/guides/blog-subscribers#jobs) has the jobs that these tests run. To test two people editing at once, see [save records](/guides/save-records#conflicts).
