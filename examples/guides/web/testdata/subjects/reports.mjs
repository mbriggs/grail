import {pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,write,edit,migration}=tools(app,run)
  const code=pick(chapter("reports",10))
  const fail="if err != nil { t.Fatal(err) }\n"
  sh(code("AddViewsToPosts"))
  edit(migration("add_views_to_posts"),'"views" INTEGER','"views" INTEGER NOT NULL DEFAULT 0')
  sh("grail db:migrate")
  write("domain/author_totals.go",code("type AuthorTotal struct"))
  write("domain/tries/reports_test.go",`package tries

import (
	"testing"
	"time"

	"example.com/blog/domain"
	"example.com/blog/internal/testapp"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

${code("type Byline struct")}
func TestReports(t *testing.T) {
	ctx, db := t.Context(), testapp.Records(t)
	p := domain.Posts
	ada, err := domain.Users.Create(ctx, db, domain.Users.EmailAddress.Set("ada@example.org"), domain.Users.PasswordDigest.Set("x"))
	${fail}	// Twelve posts with 1 to 12 views. Ada wrote 1 to 4, and the last isn't published.
	for i := range int64(12) {
		row := record.Row[domain.Post]{p.Title.Set("Herons"), p.Body.Set("Two."), p.Views.Set(i + 1)}
		if i < 4 {
			row = append(row, p.UserID.Set(ada.ID))
		}
		if i < 11 {
			row = append(row, p.PublishedAt.Set(time.Now()))
		}
		_, err := p.Create(ctx, db, row...)
		${fail}	}
	for _, post := range []int64{5, 5, 6} {
		_, err := domain.Comments.Create(ctx, db, domain.Comments.PostID.Set(post), domain.Comments.Author.Set("Cy"), domain.Comments.Body.Set("Nice."))
		${fail}	}
	{
		${code("published := ")}		${fail}		if total != 66 {
			t.Fatal(total)
		}
		${code("arel.Derived(")}		${fail}		if recent != 65 {
			t.Fatal(recent)
		}
		none, err := record.Pick(ctx, db, arel.Average(p.Where(p.ID.Eq(99)), arel.NumberOf(p.Views)))
		${fail}		if none != nil {
			t.Fatal(*none)
		}
		totals, err := domain.AuthorTotals(ctx, db, published)
		${fail}		if len(totals) != 2 || totals[0].UserID != nil || totals[0].Posts != 7 || totals[0].Views != 56 || *totals[1].UserID != ada.ID || totals[1].Posts != 4 || totals[1].Views != 10 {
			t.Fatalf("%+v", totals)
		}
	}
	{
		${code("discussed := ")}		${fail}		if len(posts) != 1 || posts[0].ID != 5 {
			t.Fatal(posts)
		}
		${code("ofPost := ")}		${fail}		if len(quiet) != 10 {
			t.Fatal(len(quiet))
		}
	}
	{
		${code("authors := ")}		${fail}		if len(bylines) != 12 || *bylines[0].Email != "ada@example.org" || bylines[11].Email != nil {
			t.Fatal(bylines)
		}
	}
	{
		${code("pinned := ")}		${fail}		if len(posts) != 12 || posts[0].ID != 8 || posts[1].ID != 3 || posts[2].ID != 12 {
			t.Fatal(posts)
		}
	}
	{
		${code("FindMany(")}		${fail}		if len(posts) != 2 || posts[0].ID != 8 || posts[1].ID != 3 {
			t.Fatal(posts)
		}
		if _, err := p.FindMany(ctx, db, p.Key(8), p.Key(99)); err == nil {
			t.Fatal("no error for a missing post")
		}
	}
}
`)
  sh("gofmt -w domain && grail lint && go test -v -count=1 ./domain/tries -run '^TestReports$'")
}
