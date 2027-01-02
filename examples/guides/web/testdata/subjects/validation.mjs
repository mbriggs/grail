import assert from "node:assert/strict"
import {pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,write,edit,migration}=tools(app,run)
  const code=pick(chapter("validation",13))
  sh("grail generate model Category name:string:uniq user:references && grail generate migration AddCategoryToPosts category:references summary:text && grail generate model Event starts_at:datetime ends_at:datetime")
  edit(migration("create_categories"),'"name" TEXT,','"name" TEXT NOT NULL,')
  edit(migration("create_categories"),'"user_id" INTEGER NOT NULL','"user_id" INTEGER')
  edit(migration("add_category_to_posts"),'"category_id" INTEGER NOT NULL','"category_id" INTEGER')
  sh("grail db:migrate")

  write("domain/tries/rules.go",`package tries

import (
	"context"
	"fmt"
	"strings"
	"time"

	"example.com/blog/domain"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
)

type Input struct {
	Title, Body, Email string
	Summary            *string
}

${code("func (in Input) Validate()").replace("\treturn errs\n","\t"+code("model.Value(").trim().split("\n").join("\n\t")+"\n\treturn errs\n")}
type when struct{ StartsAt, EndsAt time.Time }

func (in when) Validate() model.Errors[domain.Event] {
	var errs model.Errors[domain.Event]
	e := domain.Events
	${code('"too_early"')}	${code("AddBase(")}	return errs
}

func address(in Input) model.Errors[domain.User] {
	var errs model.Errors[domain.User]
	${code("mailer.ValidAddress(")}	return errs
}

type form struct{ errs model.Errors[domain.Post] }

func (f *form) AddErrors(errs model.Errors[domain.Post]) { f.errs = errs }

func tidy(f *form, in Input) Input {
	in = in.tidy()
	f.AddErrors(in.Validate())
	return in
}

${code("strings.ToLower(")}
func name(ctx context.Context, db record.DB, name string) (domain.Category, error) {
	${code("IsUniqueConflict(")}	if err != nil {
		return domain.Category{}, err
	}
	return row, nil
}

func choose(ctx context.Context, tx record.DB, user domain.User, category int64) (domain.Post, error) {
	${code("model.References[")}	return domain.Post{}, nil
}

func report(err error) error {
	${code("model.Issues(err)")}}
`)
  const test=code("func TestTitleLength(")
  write("domain/tries/rules_test.go",`package tries

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"example.com/blog/domain"
	"example.com/blog/internal/testapp"
)

func TestRules(t *testing.T) {
	errs := Input{Title: " "}.Validate()
	if errs.Len() != 2 || !errs.HasCode(domain.Posts.Title, "blank") {
		t.Fatal(errs.Err())
	}
	${code("errs.HasCode(")}	short := "Two."
	if errs := (Input{Title: "Herons", Body: "Two.", Summary: &short}).Validate(); errs.Len() != 1 || !errs.HasCode(domain.Posts.Summary, "too_short") {
		t.Fatal(errs.Err())
	}
	now := time.Now()
	early := when{now, now}.Validate()
	if !early.HasCode(domain.Events.EndsAt, "too_early") || !early.HasCode(nil, "closed") {
		t.Fatal(early.Err())
	}

	var f form
	if in := tidy(&f, Input{Title: " Herons ", Email: " Ada@Example.org "}); in.Title != "Herons" || in.Email != "ada@example.org" || f.errs.Len() != 1 {
		t.Fatal(in, f.errs.Err())
	}

	f.errs.AddBase("closed", "This blog is closed.")
	f.errs = Input{Body: "Two."}.Validate()
	f.errs.AddBase("closed", "This blog is closed.")
	got, err := json.Marshal(f.errs)
	if err != nil {
		t.Fatal(err)
	}
	var have, want map[string][]string
	if json.Unmarshal(got, &have) != nil || json.Unmarshal([]byte(${"`"}${code('{"title"').trim()}${"`"}), &want) != nil || len(have) != 2 || have["title"][0] != want["title"][0] || have["base"][0] != want["base"][0] {
		t.Fatal(string(got))
	}
	if report(f.errs.Err()) != nil || report(errors.New("down")) == nil {
		t.Fatal("told the two apart wrongly")
	}
}

func TestDatabaseRules(t *testing.T) {
	ctx, db := t.Context(), testapp.Records(t)
	birds, err := name(ctx, db, "Birds")
	if err != nil {
		t.Fatal(err)
	}
	ada, err := domain.Users.Create(ctx, db, domain.Users.EmailAddress.Set("ada@example.org"), domain.Users.PasswordDigest.Set("x"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := choose(ctx, db, ada, birds.ID); err == nil || report(err) != nil {
		t.Fatal("used a category of somebody else", err)
	}
	if _, err := domain.Categories.Update(ctx, db, birds.ID, domain.Categories.UserID.Set(ada.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := name(ctx, db, "Birds"); report(err) != nil || err == nil {
		t.Fatal(err)
	}
	if _, err := choose(ctx, db, ada, birds.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := choose(ctx, db, ada, birds.ID+1); err == nil || report(err) != nil {
		t.Fatal(err)
	}
}
`)
  write("domain/tries/title_test.go",`package tries

import (
	"strings"
	"testing"

	"example.com/blog/domain"
)

${test.replaceAll("post.Input","Input")}`)
  sh("gofmt -w domain/tries && go vet ./domain/tries && go test -count=1 ./domain/tries")
  // Rules change often and the generated records are slow to compile, so they mustn't depend on them.
  assert.ok(!run(app,"go list -deps ./domain").includes("example.com/blog/domain/post"))
}
