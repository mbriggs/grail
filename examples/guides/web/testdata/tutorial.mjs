// Runs every command and edit in the guides, as a reader would.
import {readSite} from "./reading.mjs"
import {finishBlog} from "./blog.mjs"
import assert from "node:assert/strict"
import {privateClipboard} from "../../../../internal/testcases/clipboard.mjs"
import {launchBrowser} from "../../../../internal/testcases/browser.mjs"
import {spawn, execFileSync} from "node:child_process"
import {readFileSync, writeFileSync} from "node:fs"
import {join, resolve} from "node:path"
import {on, once} from "node:events"
import {createInterface} from "node:readline"

const browser = await launchBrowser("chromium")
const root = resolve("../../..")
const workspace = process.env.GUIDE_WORKSPACE
let examples

// Adding a fenced example also requires adding a check for it.
function chapter(slug,count) {
  const path="/guides/"+slug
  const blocks=examples.get(path)
  assert.equal(blocks?.length,count,path+" code blocks")
  examples.delete(path)
  return blocks
}

function run(cwd,script,env=process.env) {
  const output=execFileSync("sh", ["-ec",script], {cwd,env,encoding:"utf8",stdio:["ignore","pipe","inherit"]})
  process.stdout.write(output)
  // A misspelled -run filter or a skipped test can still exit successfully.
  for (const [,name] of script.matchAll(/-run '\^(Test\w+)\$'/g)) {
    assert.ok(output.includes("--- PASS: "+name+" ("),name+" did not pass")
  }
  return output
}

// A reader finds a section by search, copies an example and keeps the dark theme.
async function checkReader(origin) {
  const context=await browser.newContext({colorScheme:"light"})
  await privateClipboard(context)
  const page=await context.newPage()
  page.setDefaultTimeout(6000)
  await page.goto(origin)
  await page.getByRole("link",{name:"Build a blog",exact:true}).click()
  await page.waitForURL("**/guides/getting-started")
  const copy=page.getByRole("button",{name:"Copy",exact:true}).first()
  await copy.click()
  await page.getByRole("button",{name:"Copied"}).waitFor()
  assert.equal(await page.evaluate(()=>navigator.clipboard.readText()),examples.get("/guides/getting-started")[0])
  await page.keyboard.press("/")
  const search=page.getByRole("searchbox")
  await search.fill("reads your database")
  await page.getByRole("link",{name:/Security.*Somebody reads your database/}).waitFor()
  await search.press("Enter")
  await page.waitForURL("**/security#encrypt")
  assert.equal(await page.locator("dialog").isVisible(),false)
  await page.getByRole("button",{name:"Dark mode"}).click()
  await page.reload()
  assert.equal(await page.locator("html").getAttribute("data-theme"),"dark")
  await context.close()
}

try {
  execFileSync("go",["build","-o",join(workspace,"guides"),".."],{stdio:"inherit"})
  await withServer("exec ./guides",async address=>{
    examples=await readSite(browser,address)
    await checkReader(address)
  },workspace,{...process.env,GRAIL_RELOAD_VIEWS:"0",GRAIL_ENV:"test"})
  await buildBlog()
  assert.deepEqual([...examples.keys()],[],"untested guide examples")
} finally {await browser.close()}

async function withServer(script,visit,cwd,env,{detached=false,firstError}={}) {
  const server=spawn("sh",["-ec",script],{cwd,env,detached,stdio:["ignore","inherit","pipe"]})
  try {
    const lines=createInterface({input:server.stderr})
    // The test binds port zero. Reloading servers keep this address and may
    // report it before the first build finishes.
    async function listening() {
      const options={signal:AbortSignal.timeout(60000),close:["close"]}
      let pkg="", origin
      for await (const [line] of on(lines,"line",options)) {
        if (firstError?.test(line)) {
          firstError=null
        } else {
          // Go prints the package and the actual compiler diagnostic on separate lines.
          if (pkg) assert.fail(pkg+"\n"+line)
          if (line.startsWith("# ")) {
            pkg=line
            continue
          }
          const address=line.match(/127\.0\.0\.1:\d+/)
          assert.ok(address,line)
          origin="http://"+address[0]
        }
        if (origin && !firstError) return origin
      }
      assert.fail(pkg || "Server closed before reporting a listening address")
    }
    const address=await listening()
    // The server holds this request until the latest edit is built.
    async function nextBuild() {
      const response=await fetch(address,{redirect:"manual",signal:AbortSignal.timeout(60000)})
      const body=await response.text()
      assert.ok(response.status<500,response.status+"\n"+body)
      return address
    }
    if (script.trim().endsWith("grail server")) await nextBuild()
    await visit(address,nextBuild,lines)
  } finally {
    if (server.exitCode===null) {
      const done=once(server,"close")
      // Stop go run and its child together, as Ctrl+C would in a terminal.
      if (detached) process.kill(-server.pid,"SIGINT")
      else server.kill("SIGINT")
      await done
    }
  }
}

async function buildBlog() {
  const [clone,install,create,scaffold,prepare,serve,show,article]=chapter("getting-started",8)
  const [auth,user,filters,...authors]=chapter("blog-authors",18)
  assert.equal(clone.trim(),"git clone https://github.com/mbriggs/grail.git\ncd grail")
  const blog=join(workspace,"blog")
  // Install into the workspace, never into the developer's own Go programs.
  process.env.GOBIN=join(workspace,"gobin")
  process.env.PATH=process.env.GOBIN+":"+process.env.PATH
  // With this flag a program can't tell where its source is.
  if (execFileSync("go",["env","GOFLAGS"],{cwd:root,encoding:"utf8"}).includes("-trimpath")) process.env.GRAIL_ROOT=root
  run(root,install)
  run(root,create.replaceAll(" ../blog",' "$BLOG"'),{...process.env,BLOG:blog})
  run(blog,scaffold+prepare)
  const controller=join(blog,"web/controllers/posts/posts_controller.go")
  const source=readFileSync(controller,"utf8")
  assert.ok(source.includes(show.trim()))
  const page=await browser.newPage()
  page.setDefaultTimeout(6000)
  const title=page.getByLabel("Title")
  const body=page.getByLabel("Body")
  const save=page.getByRole("button",{name:"Save post"})
  const edit=page.getByRole("link",{name:"Edit post"})
  const heading=page.locator("article h2")
  let path
  await withServer("exec "+serve,async address=>{
    await page.goto(address+"/posts")
    await page.getByText("No records here.").waitFor()
    await page.getByText("New post").click()
    await body.fill("The herons are back.")
    await save.click()
    await page.getByText("Title is required.").first().waitFor()
    assert.equal(await body.inputValue(),"The herons are back.")
    await title.fill("Notes from the marsh")
    await save.click()
    await edit.waitFor()
    path=new URL(page.url()).pathname
    assert.equal(path,"/posts/1")
    await edit.click()
    await body.fill("<em>quiet</em>")
    const update=page.waitForResponse(r=>r.request().method()==="POST" && r.url()===address+path)
    await save.click()
    const response=await update
    assert.equal(response.status(),303)
    assert.equal(new URLSearchParams(response.request().postData()).get("_method"),"PATCH")
    await edit.waitFor()
    assert.equal((await page.goto(address+"/posts/98765")).status(),404)
    await page.goto(address+path)
    const file=join(blog,"web/views/posts/show.html.grail")
    writeFileSync(file,readFileSync(file,"utf8").replace(/<dl>[^]*?<\/dl>/,article.trim()))
    await page.reload()
    assert.equal(await heading.innerText(),"Notes from the marsh")
    assert.equal(await page.locator("article p").innerText(),"<em>quiet</em>")
  },blog,process.env)
  run(blog,auth)
  run(blog,"go mod tidy -diff")
  const password="a long password"
  execFileSync("sh",["-ec",user],{cwd:blog,input:password+"\n"})
  await withServer("exec "+serve,async (address,nextBuild)=>{
    await page.goto(address+path)
    await page.getByLabel("Email address").waitFor()
    writeFileSync(controller,source+"\n"+filters)
    address=await nextBuild()
    await page.goto(address+path)
    await heading.waitFor()
    await page.goto(address+"/posts")
    await page.getByText("Notes from the marsh").click()
    await edit.click()
    await page.getByLabel("Email address").fill("ada@example.org")
    await page.getByLabel("Password").fill(password)
    await page.getByRole("button",{name:"Sign in"}).click()
    await title.fill("Spring")
    await save.click()
    await heading.waitFor()
    const reader=await browser.newPage()
    await reader.goto(address+path)
    assert.equal(await reader.locator("article h2").innerText(),"Spring")
    await reader.goto(address+path+"/edit")
    await reader.getByLabel("Email address").waitFor()
    await reader.close()
  },blog,process.env)
  await page.close()
  await finishBlog(blog,authors,{chapter,browser,run,withServer})
}
