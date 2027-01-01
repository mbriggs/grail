import assert from "node:assert/strict"
import {pick, tools} from "./tools.mjs"

export async function check(app,{chapter,run,browser,withServer}) {
  const {sh,read,write,edit}=tools(app,run)
  const code=pick(chapter("updates",14))
  const controller="web/controllers/posts/posts_controller.go", show="web/views/posts/show.html.grail", streams="web/streams/streams.go"

  // The blog has live comments already.
  for (const text of ["Comments turbo.Stream[int64]",'live.Public[int64]("comments")']) assert.ok(read(streams).includes(code(text).trim()),text)
  const section=read(show).slice(read(show).indexOf("<section>"))
  write(show,'{{ view.Title(data.Title) }}\n'+code('LinkTo("Edit", view.Paths.Edit')+section.replace("<section>","<section>\n{{ TurboFrameTag(\"late\", src: view.Paths.Show(data.ID), loading: \"lazy\") }}"))
  assert.match(code("TurboFrameTag(\"comments\", src:"),/loading: "lazy"/)
  write("web/views/posts/edit.html.grail",code("{% FormWith(data) do |f| %}"))
  const shown='web.Page("posts/show", web.WithID((*PostsController).Show))'
  edit(controller,"var show = "+shown,"var show = "+code(".InFrame(").trim())

  // A click that changes two places, and a live row
  write("web/controllers/samples/comments_controller.go",`package samples

import (
	"context"
	"net/http"

	"example.com/blog/domain"
	"example.com/blog/web/controllers"
	"github.com/mbriggs/grail/helper"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

type CommentsController struct{ controllers.ApplicationController }

type CommentAdded struct {
	Comment domain.Comment
	Count   int
}

${code("const added")}
${code("const commentRow").split("\n")[0]}

func (c *CommentsController) Show(ctx context.Context, post int64) (int64, error) { return post, nil }

func (c *CommentsController) Update(ctx context.Context, post int64) (web.Response, error) {
	author, body := "Cy", "Saw two."
	${code("c.Streams.Comments.For(post).Reload(")}	if err != nil {
		return nil, err
	}
	var comment domain.Comment
	err = c.DB.Transaction(ctx, func(tx record.Tx) error {
		comment, err := domain.Comments.Order(domain.Comments.ID.Desc()).First(ctx, tx)
		if err != nil {
			return err
		}
		${code("const commentRow").trim().split("\n").at(-1)}
		return err
	})
	if err != nil {
		return nil, err
	}
	comment.Body, comment.Author = body, author
	count, postPath := 2, "/posts"
	${code("c.WantsTurboStream()")}}

func Actions(app controllers.ApplicationController) web.Actions {
	c := CommentsController{app}
	c.Paths = "/samples"
	show := web.Page("samples/show", web.WithID((*CommentsController).Show))
	c.LoadViews(show, added, commentRow)
	return web.BindActions(c, web.Methods[*CommentsController]{Show: show.Run, Update: web.WithID((*CommentsController).Update)})
}
`)
  write("web/views/comments/added.html.grail",code('TurboStream("append"'))
  write("web/views/comments/_comment.html.grail",'<p id="comment_{{ data.ID }}">{{ data.Body }}</p>\n')
  write("web/views/samples/show.html.grail",'<div id="comments"></div>\n<p id="comment_count">none</p>\n{{ TurboButtonTo("Add", view.Paths.Show(data), method: "patch") }}\n{{ ButtonTo("Plain", view.Paths.Show(data), method: "patch") }}\n')
  edit("web/resources.go","\t// grail:resources\n",'\tweb.NewRoutes(mux).Resources("samples", "id", samples.Actions(app))\n\t// grail:resources\n')
  edit("web/resources.go",'\t"example.com/blog/web/controllers/posts"\n','\t"example.com/blog/web/controllers/posts"\n\t"example.com/blog/web/controllers/samples"\n')
  edit(streams,"\ts.Comments, err =",code('live.Private("orders"').replaceAll("domain.Orders","domain.Posts").trim().split("\n").map(line=>"\t"+line).join("\n")+"\n\tif err != nil {\n\t\treturn nil, err\n\t}\n\ts.Comments, err =")
  edit(streams,"\tComments turbo.Stream[int64]\n","\tComments turbo.Stream[int64]\n\tOrders turbo.Stream[int64]\n")
  const listen=code("TurboStreamFrom(")
  assert.ok(section.includes('refresh: "comments"') && listen.includes('refresh: "morph"'))
  sh("gofmt -w web && go vet ./... && grail lint && go test -v -count=1 ./web -run '^TestPosts$'")

  await withServer("exec grail server",async address=>{
    const context=await browser.newContext(), tab=await context.newPage()
    tab.setDefaultTimeout(10000)
    await tab.goto(address+"/session/new")
    await tab.getByLabel("Email address").fill("ada@example.org")
    await tab.getByLabel("Password").fill("a long password")
    await tab.getByRole("button",{name:"Sign in"}).click()
    await tab.getByLabel("Email address").waitFor({state:"detached"})
    await tab.goto(address+"/posts/new")
    await tab.getByLabel("Title").fill("Herons")
    await tab.getByLabel("Body").fill("Two")
    await tab.getByRole("button",{name:"Save post"}).click()
    await tab.getByRole("heading",{name:"Herons"}).last().waitFor()
    const path=new URL(tab.url()).pathname, id=path.split("/").at(-1)

    // Editing in place leaves a half-written comment alone, also after a mistake.
    const comment=tab.getByRole("textbox").last()
    await comment.fill("half a comment")
    await tab.getByText("Edit",{exact:true}).click()
    await tab.getByLabel("Title").fill("")
    await tab.getByRole("button",{name:"Save post"}).click()
    await tab.getByText("Title is required.").waitFor()
    await tab.getByLabel("Title").fill("Egrets")
    await tab.getByRole("button",{name:"Save post"}).click()
    await tab.getByRole("heading",{name:"Egrets"}).last().waitFor()
    assert.equal(await comment.inputValue(),"half a comment")
    for (const frame of ["post","another"]) {
      const html=await (await context.request.get(address+path,{headers:{"Turbo-Frame":frame}})).text()
      assert.ok(html.includes('<turbo-frame id="post"'))
      assert.equal(html.includes("<main>"),frame==="another")
    }

    // A stream changes two places here, and the other page hears of it.
    const other=await context.newPage()
    await other.goto(address+"/samples/"+id)
    await other.getByRole("button",{name:"Add"}).click()
    await other.locator("#comments").getByText("Saw two.").waitFor()
    await other.locator("#comment_count").getByText("2 comments").waitFor()
    await tab.locator("turbo-frame#comments").getByText("Saw two.").waitFor()
    assert.equal(await comment.inputValue(),"half a comment")
    await other.getByRole("button",{name:"Plain"}).click()
    await other.waitForURL(address+"/posts")
    await context.close()
  },app,process.env,{detached:true})
}
