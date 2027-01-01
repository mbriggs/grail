# Make pages faster with caching

A cache keeps an answer, so that you don’t have to work it out again. It also makes old answers possible, so find out first what’s slow and whether there’s a simpler fix.

The examples add to the [finished blog](/guides/blog-subscribers).

## Find out what’s slow {#measure}

Open the page with your browser’s developer tools and look at the time the server took. Most slow pages ask the database too often. Count the queries in a test, with enough rows to notice. Save this as `web/queries_test.go`.

```go
package web_test

import (
	"testing"
	"time"

	"example.com/blog/domain"
	"example.com/blog/internal/boot"
	"example.com/blog/internal/testapp"
	"example.com/blog/web"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
)

func TestPostsQueries(t *testing.T) {
	pool := testapp.Database(t)
	p := domain.Posts
	for range 20 {
		if _, err := p.Create(t.Context(), boot.Wrap(pool), p.Title.Set("Herons"), p.Body.Set("Two."), p.PublishedAt.Set(time.Now())); err != nil {
			t.Fatal(err)
		}
	}
	counted, queries := testdb.SQLiteQueries(t, pool)
	handler, err := web.Routes(boot.Wrap(counted))
	if err != nil {
		t.Fatal(err)
	}
	reader := webtest.New(t, handler, "https://blog.example")
	reader.Get("/posts", 200) // The first visit may fill a cache.
	queries()
	reader.Get("/posts", 200)
	queries(3)
}
```

`queries()` starts counting from zero. `queries(3)` fails if the page took more than three, and prints them. On PostgreSQL, use `pgtest.Queries`. If the number grows with the rows, [load related records together](/guides/find-records#preload). If a single query is slow, it may need [an index](/guides/find-records#sql). Cache only what’s left.

## Keep the result of a query {#values}

A list of the most discussed posts has to count every comment. Nobody minds if it’s ten minutes old, which makes it a good thing to cache. Write the query in `domain/queries.sql`.

```sql
-- name: MostDiscussed :many
-- result: id int64, title string, comments int64
SELECT p.id, p.title, count(*) AS comments
FROM posts AS p
JOIN comments AS c ON c.post_id = p.id
WHERE p.published_at IS NOT NULL
GROUP BY p.id, p.title
ORDER BY comments DESC, p.id DESC
LIMIT 5;
```

The cache is a table in your database. Add it, and generate the Go function for the query.

```bash
grail generate install cache
grail db:migrate
```

In `web/controllers/posts/posts_controller.go`, import `github.com/mbriggs/grail/cache` and give `PostsController` a field for the list.

```go
Discussed cache.Values[[]domain.MostDiscussedRow]
```

Set it in `Actions`, below `c.Heading`.

```go
store := cache.Store{DB: c.DB, Namespace: "most-discussed:v1"}
c.Discussed = cache.Typed(store, cache.JSON[[]domain.MostDiscussedRow]{})
```

Then replace `Index`.

```go
type IndexPage struct {
	Posts     record.RowPage[domain.Post]
	Discussed []domain.MostDiscussedRow
}

func (c *PostsController) Index(ctx context.Context) (IndexPage, error) {
	newest := c.visible().Order(domain.Posts.PublishedAt.Desc(), domain.Posts.ID.Desc())
	posts, err := newest.ReadPage(ctx, c.DB, c.PageNumber(), 50)
	if err != nil {
		return IndexPage{}, err
	}
	keep := cache.FetchOptions{TTL: 10 * time.Minute, StaleFor: time.Minute}
	discussed, err := c.Discussed.Fetch(ctx, "top", keep, func(ctx context.Context) ([]domain.MostDiscussedRow, error) {
		return domain.MostDiscussed(ctx, c.DB)
	})
	return IndexPage{Posts: posts, Discussed: discussed}, err
}
```

In `index.html.grail`, the posts are now in `data.Posts.Rows`, and the page links need `data.Posts`. Show the new list below them.

```grail
<h2>Most discussed</h2>
<ol>
	{% for row in data.Discussed %}<li>{{ LinkTo(row.Title, view.Paths.Show(row.ID)) }}</li>{% end %}
</ol>
```

`Fetch` looks for a stored answer and only calls your function if there’s none. When the ten minutes are up, a busy page doesn’t run the query a hundred times at once. One visitor’s request does, and the others wait for its answer. If it takes longer than a minute, another one starts, so give slow work a time limit. With `StaleFor`, they get the old answer for up to a minute instead of waiting.

Reading the stored answer is a query too, and storing one takes two more. So this only helps if your own query is slower than that, as one that counts a large table is. An error isn’t stored, and the next request tries again.

The same works for an answer from another service, such as an exchange rate. Call it with a [time limit](/guides/supplier), and don’t call `Fetch` inside a transaction.

## Remove an answer, or give it a new name {#keys}

Ten minutes is too long for some changes. If an author deletes a post, its title shouldn’t stay on the page. Delete the stored answer too, in `Destroy` after the post is gone.

```go
if err == nil {
	if _, failure := c.Discussed.Delete(ctx, "top"); failure != nil {
		report.Send(ctx, failure, report.Options{})
	}
}
```

Import `github.com/mbriggs/grail/report`. The post is already gone by then, so a failure here is only reported, and the title goes when the ten minutes are up.

That’s easy for one answer that changes in one place. With more of them, somebody forgets one. It’s safer to put everything that the answer depends on into its name, which is called the key. When something changes, so does the key, and the old answer is never asked for again.

```go
// cardKey changes whenever something changes that we show of a post.
func cardKey(post domain.Post) string {
	shown := fmt.Sprintf("%d %t %q %q", post.ID, post.PublishedAt != nil, post.Title, post.Body)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(shown)))
}
```

The post is already loaded, so this costs next to nothing. Import `crypto/sha256` and `fmt`.

The ID and `UpdatedAt` would make a shorter key, but not a safe one. SQLite keeps that time in whole seconds, so the second of two quick edits would never show up. And `UpdateAll`, which the blog publishes with, doesn’t change it at all.

Change the namespace, here `most-discussed:v1`, when you store something of a different shape. Otherwise new code reads what the old code wrote.

## Keep a piece of HTML {#fragments}

Writing out a list of titles takes far less time than a query, so it isn’t worth caching. It’s different if each post goes through a lot of work first, such as turning Markdown into HTML. Then cache each post’s card. Here it is with a short excerpt, as `web/views/posts/_card.html.grail`.

```grail
<li>
	{{ LinkTo(data.Title, view.PostPath(data)) }}{% if data.PublishedAt == nil %} (draft){% end %}
	<p>{{ view.Excerpt(data) }}</p>
</li>
```

Add this next to `cardKey`. It needs `html/template`, `github.com/mbriggs/grail/cache/memory` and `github.com/mbriggs/grail/richtext`.

```go
type CardHelper struct{ controllers.ApplicationHelper }

func (CardHelper) PostPath(post domain.Post) string { return web.Paths("/posts").Show(post.ID) }
func (CardHelper) Excerpt(post domain.Post) string  { return richtext.Truncate(post.Body, 200, "…") }

var card = web.Fragment[CardHelper, domain.Post]{Entry: "posts/_card.html.grail", Revision: "1"}
var cards = memory.New[template.HTML](8 << 20)
```

Pass `card` to `c.LoadViews` with the other views, give `IndexPage` a field `Cards template.HTML`, and fill it in `Index`.

```go
html, err := card.Collection(c, cards, posts.Rows, cardKey)
if err != nil {
	return IndexPage{}, err
}
```

The list in the template becomes `<ul>{{ data.Cards }}</ul>`. Grail notices when you edit the template. It doesn’t notice a change to `CardHelper`, so change `Revision` then.

A card’s `view` is a `CardHelper`, which knows nothing about the visitor. That’s on purpose, because the next visitor gets the same HTML.

## Let the browser keep a copy {#browser}

The browser can keep an answer and ask whether it’s still good. If it is, you send a short 304 without the page. Offer each post as plain text, with this action.

```go
func (c *PostsController) Text(ctx context.Context, id int64) (web.Response, error) {
	post, err := c.read(ctx, id)
	if err != nil {
		return nil, err
	}
	return c.Revalidate("text/plain; charset=utf-8", []byte(cardKey(post)), time.Time{}, func(out io.Writer) error {
		_, err := io.WriteString(out, post.Title+"\n\n"+post.Body+"\n")
		return err
	}), nil
}
```

Register it in `Actions` as `"GET text": web.WithID((*PostsController).Text),` under `Member`, and add `"GET text"` to the public actions in `Filters`.

The function only runs when the browser’s copy is out of date. `read` runs every time, before anything else, so somebody who may no longer see the post gets a 404 and not a 304.

This doesn’t help an ordinary page with a form. Each copy of a form carries a fresh token, so no two are the same.

## Let everyone share a copy {#public}

Some answers are the same for everybody, such as a feed. Programs ask for it all day long, and a proxy in front of your application can answer most of them. Save this as `web/feed.go`.

```go
package web

import (
	"encoding/json"
	"net/http"
	"time"

	"example.com/blog/domain"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

var feedCache = web.PublicCache{MaxAge: 5 * time.Minute, StaleWhileRevalidate: time.Hour}

type feedItem struct {
	ID   int64  `json:"id,string"`
	URL  string `json:"url"`
	Name string `json:"title"`
	Text string `json:"content_text"`
}

// feed lists the latest posts for feed readers. See jsonfeed.org.
func feed(db record.DB, origin string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := domain.Posts
		posts, err := p.Where(p.PublishedAt.IsNotNull()).Order(p.PublishedAt.Desc(), p.ID.Desc()).Limit(20).All(r.Context(), db)
		if err != nil {
			web.Failure(w, r, err)
			return
		}
		items := []feedItem{}
		for _, post := range posts {
			items = append(items, feedItem{post.ID, origin + web.Paths("/posts").Show(post.ID), post.Title, post.Body})
		}
		body, err := json.Marshal(map[string]any{"version": "https://jsonfeed.org/version/1.1", "title": "Blog", "items": items})
		if err == nil {
			err = web.Send(r.Context(), w, feedCache.Bytes(r, web.JSON, body))
		}
		if err != nil {
			web.Failure(w, r, err)
		}
	}
}
```

Add it in `web/routes.go`, next to the assets. `BLOG_ORIGIN` is the setting that the worker uses for links in emails.

```go
public.HandleFunc("GET /feed.json", feed(db, cmp.Or(os.Getenv("BLOG_ORIGIN"), "https://blog.example.org")))
```

For five minutes, browsers and proxies use their copy without asking. For another hour they may still show it while they fetch a new one. You can’t call it back in that time, not even for a post you deleted. If that’s too long, set a shorter `MaxAge` and leave out `StaleWhileRevalidate`.

The `public` routes have no sign-in and set no cookies, and Grail refuses to send a public answer that does. That also rules out your controllers, because their pages can have forms.

Stylesheets, scripts and images in `web/assets` need nothing from you. Their addresses change with their contents, so browsers keep them for a year.

## Keep one person’s page away from another {#private}

This is the mistake that hurts. A cached answer goes to whoever asks next, so ask of each one who may see it.

- If everybody gets the same, cache it.
- If it depends on the person, leave it out of the cache or put `c.UserID` in the key. The same goes for language, currency or role.
- Never cache forms, tokens or a page that says who’s signed in.

The blog’s list shows your own drafts, so the whole list must not be cached. Each card may be, since `visible` picks the posts afresh for every visitor.

Store IDs and the few values you show, not whole records. A stored record would bring along columns you never meant to keep, and its values are old by the time you change and save it.

## Choose where it lives {#store}

| Store | Good for | Keep in mind |
| --- | --- | --- |
| `cache.Store` | Answers that take real work, shared by all servers | Each read is a query |
| `memory.New` | HTML and other text | Each server has its own copy, and it’s gone after a restart |
| `Discussed.Local()` | The same answer several times in one request | Make one for each request |

Memory has a limit, 8 MB in the example, and drops what wasn’t used for longest. The table grows until you clean it up. That doesn’t matter for a single key. With a key for each post, run [Prune from a job](/guides/cache#cleanup).

If the table can’t be read, `Fetch` returns the error, and here the whole page fails. That’s fine for a cache in the same database as the posts. If yours is elsewhere, log the error and show the page without the list.

A cache may be emptied at any time. If the application breaks without it, it isn’t a cache but data, and belongs in a table of its own.

## Test it {#test}

Test that a change shows up, since that’s what a cache gets wrong. Save this as `web/caching_test.go`.

```go
package web_test

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestCaching(t *testing.T) {
	db := requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	reader := webtest.New(t, handler, "https://blog.example")
	ada := signedIn(t, db, reader, "ada@example.org")
	post := url.Values{"post[title]": {"Herons"}, "post[body]": {"Two."}}
	path := ada.Submit("/posts/new", "/posts", post, 303).Header().Get("Location")

	webtest.AssertText(t, ada.Get("/posts", 200), "(draft)")
	if strings.Contains(reader.Get("/posts", 200).Body.String(), "Herons") {
		t.Fatal("a guest sees the draft")
	}
	reader.Get(path+"/text", 404)
	ada.Press(path, "Publish", nil, 303)
	if strings.Contains(ada.Get("/posts", 200).Body.String(), "(draft)") {
		t.Fatal("still a draft")
	}

	text := func(tag string, status int) string {
		r := httptest.NewRequest("GET", path+"/text", nil)
		r.Header.Set("If-None-Match", tag)
		return reader.Do(r, status).Header().Get("ETag")
	}
	tag := text("", 200)
	text(tag, 304)
	post.Set("post[title]", "Egrets")
	ada.Submit(path+"/edit", path, post, 303)
	webtest.AssertText(t, reader.Get("/posts", 200), "Egrets")
	text(tag, 200)
}
```

The draft matters most here. Ada’s visit puts its card in the cache, and a guest who comes next still doesn’t see it.

## Where to go next {#next}

[Cache a shipping quote](/guides/cache) tries out versions and lifetimes with a slow service. [Reuse a product card](/guides/cards) follows one card through the server’s and the browser’s cache. [Operate a shared quote cache](/guides/cache-operations) covers encryption, outages and limits.
