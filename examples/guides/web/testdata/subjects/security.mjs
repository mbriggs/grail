import assert from "node:assert/strict"
import {pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit,fails}=tools(app,run)
  const code=pick(chapter("security",11))
  const posts="web/controllers/posts/posts_controller.go", show="web/views/posts/show.html.grail"

  write(posts,read(posts)+"\n"+code("PostsController) Formatted"))
  edit(posts,"import (\n",'import (\n"html/template"\n"github.com/mbriggs/grail/richtext"\n')
  edit(show,"{{ data.Body }}","{{ view.Formatted(data.Post) }}")
  edit("web/routes.go",'Scripts: []string{"/assets/"},',code("stats.example.org").trim())
  assert.ok(read("web/controllers/sessions_controller.go").includes("c.ReturnTo("),"sign-in checks where it returns")
  write(posts,read(posts)+`
//grail:ignore unused-action It shows the lines of the guide, and no page needs it.
func (c *PostsController) Back(context.Context) (web.Response, error) {
	${code("c.ReturnTo")}}
`)
  write("domain/previews_test.go",`package domain_test

import (
	"testing"
	"time"

	"github.com/mbriggs/grail/publichttp"
)

${code("var previews")}
func TestPreviews(t *testing.T) {
	if res, err := previews.Get("http://127.0.0.1:5432/"); err == nil {
		res.Body.Close()
		t.Fatal("reached a private address")
	}
}
`)
  const query=(text)=>`package domain

import (
	"context"

	"github.com/mbriggs/grail/record"
)

func Titled(ctx context.Context, db record.DB, title string) ([]int64, error) {
	${text}	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func Sorted(ctx context.Context, db record.DB, sort string) ([]Post, error) {
	p := Posts
	${code("order := p.PublishedAt")}	return p.Order(order).All(ctx, db)
}
`
  write("domain/vault.go",`package domain

import (
	"encoding/hex"
	"errors"
	"time"

	"github.com/mbriggs/grail/signed"
)

${code("type Vault struct")}
func InvitationLink(key []byte, invitation Post, check func(*signed.Verifier[int64], string) error) error {
	${code("invitations.SignURL")}	if err != nil {
		return err
	}
	return check(invitations, token)
}
`)
  write("domain/vault_test.go",`package domain_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"example.com/blog/domain"
	"github.com/mbriggs/grail/signed"
)

func TestVault(t *testing.T) {
	old, next := strings.Repeat("0a", 32), strings.Repeat("0b", 32)
	first, err := domain.NewVault(old)
	both, err2 := domain.NewVault(old, next)
	last, err3 := domain.NewVault(next)
	if err := errors.Join(err, err2, err3); err != nil {
		t.Fatal(err)
	}
	locked, err := first.Lock("a key")
	again, err2 := both.Lock("a key")
	if err != nil || err2 != nil || strings.Contains(locked, "a key") || locked == again {
		t.Fatal(locked, again, err, err2)
	}
	if text, err := both.Unlock(locked); err != nil || text != "a key" {
		t.Fatal(text, err)
	}
	if _, err := last.Unlock(locked); err == nil {
		t.Fatal("the new key opened an old value")
	}
	if text, err := last.Unlock(again); err != nil || text != "a key" {
		t.Fatal(text, err)
	}
	err = domain.InvitationLink(bytes.Repeat([]byte{1}, 32), domain.Post{ID: 7}, func(v *signed.Verifier[int64], token string) error {
		if id, err := v.Verify(token); err != nil || id != 7 {
			t.Error(id, err)
		}
		if _, err := v.Verify("x" + token); err == nil {
			t.Error("took a changed token")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
`)
  write("domain/titled_test.go",`package domain_test

import (
	"testing"

	"example.com/blog/domain"
	"example.com/blog/internal/testapp"
)

func TestTitled(t *testing.T) {
	ctx, db := t.Context(), testapp.Records(t)
	p := domain.Posts
	for _, title := range []string{"Herons", "Egrets"} {
		if _, err := p.Create(ctx, db, p.Title.Set(title), p.Body.Set("Two.")); err != nil {
			t.Fatal(err)
		}
	}
	if ids, err := domain.Titled(ctx, db, "Herons"); err != nil || len(ids) != 1 {
		t.Fatal(ids, err)
	}
	if ids, err := domain.Titled(ctx, db, "' OR '1'='1"); err != nil || len(ids) != 0 {
		t.Fatal(ids, err)
	}
	rows, err := domain.Sorted(ctx, db, "title")
	if err != nil || rows[0].Title != "Egrets" {
		t.Fatal(rows, err)
	}
}
`)
  write("domain/titled.go",query(code("'\"+title+\"'")))
  fails("gofmt -w domain && go test -count=1 ./domain -run TestTitled","TestTitled")
  fails("grail lint","dynamic-sql-string")
  write("domain/titled.go",query(code("title = ?")))
  write("web/security_test.go",code("func TestAttacks"))
  sh("gofmt -w web domain && grail lint && go vet ./... && go test -count=1 ./web ./domain/...")
  // It needs the network, and would fail whenever somebody finds a hole.
  assert.ok(code("govulncheck").includes("./..."))

  // Each of these would undo a default, so the guide's promises have to hold.
  write("web/defaults_test.go",`package web_test

import (
	"testing"

	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestDefaults(t *testing.T) {
	handler, err := web.Routes(requestDB(t))
	if err != nil {
		t.Fatal(err)
	}
	h := webtest.New(t, handler, "https://blog.example").Get("/posts", 200).Header()
	if h.Get("X-Frame-Options") != "DENY" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(h)
	}
}
`)
  sh("go test -count=1 ./web -run TestDefaults")
  fails("printf 'package domain\\n\\nimport \"html/template\"\\n\\nfunc Bold(s string) template.HTML { return template.HTML(s) }\\n' > domain/bold.go; grail lint","raw-html-sink")
}
