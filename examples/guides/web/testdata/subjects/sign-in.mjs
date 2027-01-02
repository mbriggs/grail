import assert from "node:assert/strict"
import {pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit,migration}=tools(app,run)
  const code=pick(chapter("sign-in",13))
  const posts="web/controllers/posts/posts_controller.go", subscribers="web/controllers/subscribers/subscribers_controller.go"
  const base="web/controllers/application_controller.go"
  const squeeze=text=>text.trim().replace(/\s+/g," ") // The guide indents less than the file.
  for (const text of ['{Skip: "sign_in"',"web.Limit[","own() record"]) assert.ok(squeeze(read(posts)).includes(squeeze(code(text))),"the blog's rule "+text)
  assert.ok(read("web/routes.go").includes(code("app.Limits =").trim()),"the blog's counters")

  edit("web/views/layouts/application.html.grail","\t<main>\n",code("<nav>")+"\t<main>\n")
  sh(code("AddEditorToUsers"))
  const added=migration("add_editor_to_users")
  write(added,code("ADD COLUMN editor")+read(added).slice(read(added).indexOf("\n---- create above")))
  sh("bin/grail db:migrate")
  write(base,read(base)+"\n"+code("RequireEditor turns"))
  edit(base,"import (\n",'import (\n"context"\n"example.com/blog/domain"\n')
  edit(subscribers,'\t\t{Skip: "sign_in"},\n',code("RequireEditor, Only"))
  write(subscribers,read(subscribers)+"\n"+code("SubscribersController) Index("))
  edit(subscribers,"\tc.LoadViews(newPage, show)\n",code("subscribers/index"))
  edit(subscribers,"\t\tNew:     newPage.Run,\n","\t\tNew:     newPage.Run,\n\t\tIndex: index.Run,\n")
  write("web/views/subscribers/index.html.grail",code("Nobody has subscribed yet.</li>"))
  write("web/editors_test.go",code("func TestEditors"))
  write("web/links_test.go",`package web_test

import (
	"testing"

	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestSignInLinks(t *testing.T) {
	db := requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	reader := webtest.New(t, handler, "https://blog.example")
	webtest.AssertText(t, signedIn(t, db, reader, "ada@example.org").Get("/posts", 200), "Account")
	webtest.AssertText(t, reader.Get("/posts", 200), "Sign in")
}
`)
  sh("gofmt -w web && bin/grail lint && go test -count=1 ./web")
}
