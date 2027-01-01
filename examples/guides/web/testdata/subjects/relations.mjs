import {pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit,migration}=tools(app,run)
  const code=pick(chapter("relations",13))
  const fail="if err != nil { t.Fatal(err) }\n"

  // The blog's comments name their author in text. Give them one from users, as in the guide.
  sh("rm -rf domain/comment && grail generate migration AddUserToComments user:references && grail generate model Profile user:references:uniq bio:text")
  edit(migration("add_user_to_comments"),'"user_id" INTEGER NOT NULL','"user_id" INTEGER')
  edit(migration("add_user_to_comments"),"---- create above",'ALTER TABLE "comments" DROP COLUMN "author";\n\n---- create above')
  sh(code("CreateJoinTablePostsTags"))
  edit("grail.json",'"associations": true','"associations": true, '+code('"through"').trim())
  sh("grail db:migrate && grail db:generate")

  write("domain/tries/relations_test.go",`package tries

import (
	"testing"
	"time"

	"example.com/blog/domain"
	"example.com/blog/internal/testapp"
	"github.com/mbriggs/grail/record"
)

func TestRelations(t *testing.T) {
	ctx, db := t.Context(), testapp.Records(t)
	user, err := domain.Users.Create(ctx, db, domain.Users.EmailAddress.Set("ada@example.org"), domain.Users.PasswordDigest.Set("x"))
	${fail}	post, err := domain.Posts.Create(ctx, db, domain.Posts.Title.Set("Herons"), domain.Posts.Body.Set("Two."), domain.Posts.UserID.Set(user.ID))
	${fail}	quiet, err := domain.Posts.Create(ctx, db, domain.Posts.Title.Set("Egrets"), domain.Posts.Body.Set("None."))
	${fail}	{
		${code("c.Body.Set(")}		${fail}		if comment.PostID != post.ID {
			t.Fatal(comment)
		}
		if _, err := domain.Posts.Comments.For(&quiet).Update(ctx, db, comment, c.Body.Set("Mine now.")); err == nil {
			t.Fatal("changed a comment of another post")
		}
		if _, err := c.Update(ctx, db, comment.ID, c.UserID.Set(user.ID)); err != nil {
			t.Fatal(err)
		}
	}
	{
		${code("Preload(domain.Posts.Comments, domain.Posts.User)")}		${fail}		if len(posts) != 2 || posts[1].User == nil || len(posts[1].Comments) != 1 || posts[0].Comments == nil || len(posts[0].Comments) != 0 {
			t.Fatal(posts)
		}
	}
	{
		posts, err := domain.Posts.Preload(${code("Comments.Preload(").trim()}).All(ctx, db)
		${fail}		if posts[0].Comments[0].User == nil {
			t.Fatal("no author")
		}
	}
	{
		${code("recent := ")}		${fail}		if len(posts) != 2 {
			t.Fatal(posts)
		}
		posts, err = domain.Posts.Order(domain.Posts.ID.Asc()).All(ctx, db)
		${fail}		if posts[0].Comments != nil {
			t.Fatal("loaded without asking")
		}
		${code("record.Preload(").replace("err :=","err =")}		${fail}		if posts[0].User == nil {
			t.Fatal("no author")
		}
	}
	{
		${code("latest, err :=").replace("count, err :=",fail+"\t\tcount, err :=")}		${fail}		if latest.Body != "Saw two." || count != 1 {
			t.Fatal(latest, count)
		}
	}
	{
		tag, err := domain.Tags.Create(ctx, db, domain.Tags.Name.Set("birds"))
		${fail}		tags := domain.Posts.TagsThroughPostsTags
		if _, err := tags.CreateLink(ctx, db, post, tag); err != nil {
			t.Fatal(err)
		}
		if _, err := tags.CreateLink(ctx, db, post, tag); err == nil {
			t.Fatal("the same pair twice")
		}
		${code("Preload(domain.Posts.TagsThroughPostsTags)")}		${fail}		if len(posts[0].TagsThroughPostsTags) != 1 {
			t.Fatal(posts)
		}
		if _, err := domain.Posts.Destroy(ctx, db, post.ID); err == nil {
			t.Fatal("deleted a post with tags")
		}
		if removed, err := tags.DeleteLinks(ctx, db, post, tag); err != nil || removed != 1 {
			t.Fatal(removed, err)
		}
	}
	{
		_, err = domain.Posts.Comments.For(&post).Create(ctx, db, domain.Comments.Body.Set("Three."), domain.Comments.UserID.Set(user.ID))
		${fail}		${code("SelectFrom(")}		${fail}		if len(posts) != 1 {
			t.Fatal(posts)
		}
		${code("CountExpr()")}		first, err := popular.First(ctx, db)
		${fail}		if first.ID != post.ID {
			t.Fatal(first)
		}
	}
	profile, err := domain.Profiles.Create(ctx, db, domain.Profiles.UserID.Set(user.ID))
	${fail}	users, err := domain.Users.Preload(domain.Users.Profile).All(ctx, db)
	${fail}	if users[0].Profile == nil || users[0].Profile.ID != profile.ID {
		t.Fatal(users)
	}
	_ = time.Now
	_ = record.Preload[domain.Post]
}
`)
  // The links' own example compiles as the guide writes it.
  write("domain/tries/links_test.go",`package tries

import (
	"context"

	"example.com/blog/domain"
	"github.com/mbriggs/grail/record"
)

func link(ctx context.Context, db record.DB, post domain.Post, tag domain.Tag) (int64, error) {
	${code("CreateLink(").replace("removed, err :=","if err != nil {\n\t\treturn 0, err\n\t}\n\tremoved, err :=")}	return removed, err
}

var _ = link
`)
  sh("gofmt -w domain/tries && go test -count=1 ./domain/tries")
}
