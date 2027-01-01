import assert from "node:assert/strict"
import {execFileSync} from "node:child_process"
import {method, pick, tools} from "./tools.mjs"

export async function check(app,{chapter,run,withServer}) {
  const {sh,read,write,edit,at}=tools(app,run)
  const code=pick(chapter("commands",13))
  const posts="web/controllers/posts/posts_controller.go", show="web/views/posts/show.html.grail"

  const routes=sh(code("grail routes GET /posts/1"))
  assert.match(routes,/PostsController \(Show\)/)
  assert.match(routes,/PostsController\.Comment/)
  sh(code("grail lint\n"))
  sh("grail fmt --check web && grail db:generate && grail db:generate --check && grail db:migrate:status")

  // The commands in the tables that don't run below have to be ones that Grail knows.
  const help=sh("grail help")
  for (const command of ["grail new [--sqlite]","grail check --deploy","grail generate controller NAME --from TABLE","grail generate live",
    "grail generate oauth","grail generate mcp","grail generate browser","grail generate stimulus NAME","grail jobs:queues","grail db:backup"]) assert.ok(help.includes(command),command)

  // What a generator wrote shows up in Git. The copy has no repository yet.
  sh("git init -q && git add -A && git -c user.name=Ada -c user.email=ada@example.org commit -qm Blog")
  sh("grail generate scaffold Link url:string && grail generate controller Reports Overview && grail generate job domain SendDigest && grail db:migrate")
  const changed=sh(code("grail db:rollback\n"))
  assert.match(changed,/down \d+_create_links\.sql/)
  assert.match(changed,/\?\? domain\/link\//)
  assert.match(changed,/ M web\/resources\.go/)
  sh("grail db:migrate && grail generate migration AddNoteToPosts note:text && grail db:migrate")

  sh(code("db/try.sqlite3"))
  write(".env","BLOG_COMMENTS_CLOSED=true\n")
  assert.equal(sh(code(". ./.env")+'echo "$BLOG_COMMENTS_CLOSED"').trim(),"true")
  assert.match(read(".gitignore"),/^\.env$/m)

  write("web/settings.go",code("func commentsClosed"))
  edit("web/controllers/application_controller.go","\tHeading string\n","\tHeading string\n"+code("CommentsClosed bool"))
  edit("web/routes.go","\tapp := application(db)\n","\tapp := application(db)\n"+code("closed, err := commentsClosed()"))
  const form=read(show).match(/\{% FormWith\(data\.Form\)[^]*?\n\t?\{% end %\}\n/)
  assert.ok(form,"the comment form")
  edit(show,form[0],code("Comments are closed today.</p>"))
  const comment=method(read(posts),"PostsController","Comment"), start=comment.indexOf("\n")+1
  edit(posts,comment,comment.slice(0,start)+code("return c.RedirectWithNotice")+comment.slice(start))
  write("web/settings_test.go",`package web_test

import (
	"net/url"
	"strings"
	"testing"

	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestCommentsClosed(t *testing.T) {
	db := requestDB(t)
	visit := func(setting string) *webtest.Session {
		t.Setenv("BLOG_COMMENTS_CLOSED", setting)
		handler, err := web.Routes(db)
		if err != nil {
			t.Fatal(err)
		}
		return webtest.New(t, handler, "https://blog.example")
	}
	open := visit("")
	ada := signedIn(t, db, open, "ada@example.org")
	path := ada.Submit("/posts/new", "/posts", url.Values{"post[title]": {"Herons"}, "post[body]": {"Two."}}, 303).Header().Get("Location")
	ada.Press(path, "Publish", nil, 303)
	open.Submit(path, path+"/comments", url.Values{"comment[author]": {"Cy"}, "comment[body]": {"Saw them."}}, 303)

	closed := visit("true")
	shown := closed.Get(path, 200)
	webtest.AssertText(t, shown, "Comments are closed today.")
	if strings.Contains(shown.Body.String(), "Post comment") {
		t.Fatal("the form is still there")
	}
	late := closed.FormValues(closed.Get("/subscribers/new", 200), "/subscribers", nil)
	late.Set("comment[author]", "Dee")
	late.Set("comment[body]", "Too late.")
	closed.Post(path+"/comments", late, 303)
	if strings.Contains(closed.Get(path, 200).Body.String(), "Too late.") {
		t.Fatal("a late comment was saved")
	}

	t.Setenv("BLOG_COMMENTS_CLOSED", "maybe")
	if _, err := web.Routes(db); err == nil || !strings.Contains(err.Error(), "BLOG_COMMENTS_CLOSED") {
		t.Fatal(err)
	}
}
`)
  write("cmd/subscribers/main.go",code("func main()"))
  sh("gofmt -w web && bin/grail lint && go vet ./... && go test -count=1 ./web")
  execFileSync("sqlite3",[at("db/development.sqlite3"),"INSERT INTO subscribers(email,token,created_at,updated_at) VALUES('zoe@example.net','zoe',datetime('now'),datetime('now'))"])
  assert.match(sh(code("go run ./cmd/subscribers")),/^zoe@example\.net$/m)
  // Port 0 takes a free one.
  await withServer(code("--worker ./cmd/worker").trim()+" -p 0",async address=>assert.equal((await fetch(address+"/posts")).status,200),app,process.env,{detached:true})
}
