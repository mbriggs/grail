import assert from "node:assert/strict"
import {existsSync} from "node:fs"
import {pick, tools} from "./tools.mjs"

export async function check(app,{chapter,run,browser,withServer}) {
  const {sh,read,write,edit}=tools(app,run)
  const code=pick(chapter("rich-text",11))
  const posts="web/controllers/posts/posts_controller.go"
  if (!existsSync(app+"/web/assets/stimulus.min.js")) sh("grail generate javascript")
  sh(code("generate lexxy"))
  const input="domain/post/input.go"
  write(input,read(input).replace("import (",'import (\n"github.com/mbriggs/grail/richtext"')+"\n"+code("var bodyPolicy"))
  edit(posts,`	f, in := postFields(c.Form(id), domain.Post{}, c.Request)
	in.UserID = c.UserID
	f.AddErrors(in.Validate())
`,code("in.Clean()"))
  write(posts,read(posts).replace("import (",'import (\n"html/template"\n"github.com/mbriggs/grail/richtext"\n')+"\n"+code("Body(post domain.Post)"))
  for (const page of ["edit","new"]) {
    const path=`web/views/posts/${page}.html.grail`, text=read(path)
    const form=code('FormWith(data) do |f|')
    assert.ok(text.includes("{% FormWith(data) do |f| %}"),path)
    write(path,text.slice(0,text.indexOf("{% FormWith(data)"))+form)
  }
  edit("web/views/posts/show.html.grail",'<p style="white-space: pre-wrap">{{ data.Body }}</p>',code("view.Body(data.Post)"))
  write("domain/summary.go",`package domain

import "github.com/mbriggs/grail/richtext"

${code("func Summary")}`)
  write("domain/post/formats_test.go",`package post_test

import (
	"testing"

	"example.com/blog/domain"
	"example.com/blog/domain/post"
	"github.com/mbriggs/grail/richtext"
)

${code("func TestPostFormats")}
func TestSummary(t *testing.T) {
	if text, err := domain.Summary(domain.Post{Body: "<h2>Herons</h2><p>Two <strong>gray</strong> ones</p>"}); err != nil || text != "Herons\\n\\nTwo gray ones" {
		t.Errorf("%q %v", text, err)
	}
}
`)
  sh("gofmt -w web domain && grail lint && go vet ./... && go test -count=1 ./web ./domain/...")
  if (!browser) return
  await withServer("exec grail server",async base=>{
    const page=await browser.newPage()
    page.setDefaultTimeout(10000)
    try {
      const errors=[]
      page.on("pageerror",error=>errors.push(error.message))
      await page.goto(base+"/session/new")
      await page.getByLabel("Email address").fill("ada@example.org")
      await page.getByLabel("Password").fill("a long password")
      await page.getByRole("button",{name:"Sign in"}).click()
      await page.getByLabel("Email address").waitFor({state:"detached"})
      await page.addInitScript(code("rich-text:ready")+';document.addEventListener("rich-text:ready",()=>window.ready=true)')
      await page.goto(base+"/posts/new")
      const body=page.getByRole("textbox",{name:"Body"}).locator("visible=true")
      await page.locator("lexxy-editor:not([inert])").waitFor()

      assert.equal(await page.evaluate(()=>window.ready),true)
      assert.equal(await page.locator("lexxy-editor").getAttribute("tables"),"false")

      // An empty editor is an empty field.
      await page.getByLabel("Title").fill("Herons")
      await body.click()
      await page.keyboard.type("x")
      await page.keyboard.press("Backspace")
      await page.waitForTimeout(300)
      await page.getByRole("button",{name:"Save post"}).click()
      await page.getByText("Body is required.").first().waitFor()

      await page.locator("lexxy-editor:not([inert])").waitFor()
      await body.click()
      await page.keyboard.type("Two ")
      await page.keyboard.press("ControlOrMeta+b")
      await page.keyboard.type("gray")
      await page.waitForTimeout(300)
      await page.getByRole("button",{name:"Save post"}).click()
      await page.locator(".lexxy-content strong",{hasText:"gray"}).waitFor()

      // A field for paragraphs. What people paste or type as Markdown becomes paragraphs.
      await page.addInitScript(code("const lines = block"))
      await page.addInitScript(()=>new MutationObserver(()=>document.querySelector("textarea")?.setAttribute("data-paragraphs","true")).observe(document,{childList:true,subtree:true}))
      await page.goto(base+"/posts/new")
      await page.locator("lexxy-editor:not([inert])").waitFor()
      const saved=()=>page.evaluate(()=>document.querySelector("textarea").value)
      const until=async(what,check)=>{
        const deadline=Date.now()+5000
        while (!await check(await saved())) { assert.ok(Date.now()<deadline,what+": "+await saved()); await page.waitForTimeout(50) }
      }
      await body.click()
      await page.keyboard.type("# Birds")
      await page.keyboard.press("Enter")
      await page.keyboard.type("- Heron")
      await until("Markdown",html=>/^<p>Birds<\/p><p>Heron<\/p>$/.test(html))
      await page.keyboard.press("Enter")
      await page.waitForTimeout(1100) // Lexical joins quick changes into one step to undo.
      const before=await saved()
      await body.evaluate(editor=>{
        const data=new DataTransfer()
        data.setData("text/html",'<h2>Title</h2><ul><li>One <b>bold</b></li><li><a href="https://example.org">Two</a><ul><li>Deep</li></ul></li></ul><blockquote>Said</blockquote>')
        const paste=new ClipboardEvent("paste",{bubbles:true,cancelable:true})
        Object.defineProperty(paste,"clipboardData",{value:data}) // Firefox hides the data of an event made here.
        editor.dispatchEvent(paste)
      })
      await until("a paste",html=>/Title<\/p><p>One <strong>bold<\/strong><\/p><p><a href="https:\/\/example.org"[^>]*>Two<\/a><\/p><p>Deep<\/p><p>Said<\/p>/.test(html) && !/<(h2|ul|li|blockquote)/.test(html))
      await page.keyboard.press("ControlOrMeta+z")
      await until("one undo",html=>html===before)
      assert.deepEqual(errors,[])
    } finally { await page.close() }
  },app)
}
