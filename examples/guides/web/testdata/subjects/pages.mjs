import assert from "node:assert/strict"
import {readFileSync} from "node:fs"
import {pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit}=tools(app,run)
  const blocks=chapter("pages",15), code=pick(blocks)
  const controller="web/controllers/posts/posts_controller.go", base="web/controllers/application_controller.go"
  const index="web/views/posts/index.html.grail", show="web/views/posts/show.html.grail", layout="web/views/layouts/application.html.grail"
  assert.ok(read(controller).includes(code('web.Page("posts/index"').split("\n")[0]))
  assert.ok(read(controller).includes("\tdomain.Post\n\tComments []domain.Comment\n") && code("type PostPage").includes("Comments []domain.Comment"))

  write(base,read(base)+"\n"+code("ReadingTime(text string)"))
  write(base,read(base)+"\n"+code("PanelBlock("))
  edit(base,"import (\n",'import (\n"fmt"\n"html/template"\n"strings"\n')
  write(index,code("{% for post in data.Rows %}"))
  write("web/views/posts/_byline.html.grail",code("<p>{{ TimeTag(data.CreatedAt) }}"))
  write("web/views/shared/_box.html.grail",code("{% yield %}"))
  const title=code("view.Title(")
  assert.ok(read(show).startsWith(title))
  edit(show,title,title+code('view.Append("sidebar")')+code('"Delete this post?"')+code("{% LinkTo(")+'<em>{{ ReadingTime(data.Body) }}</em>\n'+code('render "posts/byline"')+code('render "shared/box"')+code("{% Panel("))
  edit(layout,"\t</main>\n","\t</main>\n"+code('view.Section("sidebar")'))

  // Each result in the table, as the page would show it
  const table=[...readFileSync(new URL("../../content/pages.md",import.meta.url),"utf8").matchAll(/^\| `((?:Number|Pluralize)\w*\(.*?\))` \| (.*) \|$/gm)]
  assert.equal(table.length,6)
  write("web/views/posts/_formats.html.grail",table.map(([,call])=>"<i>{{ "+call+" }}</i>\n").join("")+'<i>{{ ToSentence(data) }}</i>\n<i>{{ Truncate("Herons", length: 5) }}</i>\n')
  edit(show,title,title+'{% render "posts/formats", view.Names() %}\n{{ Sanitize("<b onclick=\'x()\'>safe</b>") }}{{ StripTags("<b>bare</b>") }}{{ SimpleFormat("one\\ntwo") }}{{ TimeTag(data.CreatedAt) }}{{ TimeAgoInWords(data.CreatedAt) }}{{ TextOr(data.PublishedAt == nil && false || true, "x") }}\n'.replace(/\{\{ TextOr\(.*?\) \}\}/,""))
  write(controller,read(controller)+'\nfunc (*PostsController) Names() []string { return []string{"Ada", "Ben", "Cy"} }\n')
  write("web/pages_test.go",`package web_test

import (
	"net/url"
	"strings"
	"testing"

	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestPageParts(t *testing.T) {
	db := requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	ada := signedIn(t, db, webtest.New(t, handler, "https://blog.example"), "ada@example.org")
	webtest.AssertText(t, ada.Get("/posts", 200), "No posts yet.")
	path := ada.Submit("/posts/new", "/posts", url.Values{"post[title]": {"<Herons>"}, "post[body]": {"Two."}}, 303).Header().Get("Location")
	body := ada.Get(path, 200).Body.String()
	for _, want := range []string{
		"&lt;Herons&gt;", "<aside>", "Written in May.", ", draft</p>", "<em>1 min read</em>", "<h2>About this blog</h2>", "<section id=\\"about\\" class=\\"panel wide\\"><h2>About this blog</h2><div class=\\"actions\\"><a href=\\"/posts\\">All posts</a></div><p>Notes", "data-turbo-confirm=\\"Delete this post?\\"",
		"<b>safe</b>", "bare", "<br", "<time datetime=", ${table.map(([,,result])=>JSON.stringify("<i>"+result+"</i>")).join(", ")}, "<i>Ada, Ben, and Cy</i>", "<i>He...</i>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %s in %s", want, body)
		}
	}
	if strings.Contains(body, "x()") {
		t.Error("kept an event handler")
	}
}
`)
  sh("gofmt -w web && grail lint && go test -v -count=1 ./web -run '^TestPageParts$'")

  write(index,read(index).replace("post.Title","post.Titel"))
  let output=""
  try { sh("go test -count=1 ./web -run '^TestPageParts$' 2>&1") } catch(error) { output=error.stdout }
  assert.match(output,/Titel/)
}
