// Follows the blog tutorial from page two, one edit at a time, as a reader would.
import assert from "node:assert/strict"
import {execFileSync, spawnSync} from "node:child_process"
import {appendFileSync, mkdirSync, readdirSync, readFileSync, rmSync, symlinkSync, writeFileSync, cpSync} from "node:fs"
import {dirname, join} from "node:path"
import {setTimeout as delay} from "node:timers/promises"
import {checkDatabase, checkQueries, checkRecords} from "./data.mjs"

const posts="web/controllers/posts/posts_controller.go"
const show="web/views/posts/show.html.grail"
const password="a long password"

export async function finishBlog(app,authors,{chapter,browser,run,withServer}) {
  const at=path=>join(app,path)
  const read=path=>readFileSync(at(path),"utf8")
  const append=(path,text)=>appendFileSync(at(path),"\n"+text)
  const sh=(script,env)=>run(app,script,env)

  function write(path,text) {
    mkdirSync(dirname(at(path)),{recursive:true})
    writeFileSync(at(path),text)
  }
  // Each edit names text that occurs once, so a reader can find the place too.
  function edit(path,...changes) {
    let text=read(path)
    for (const [from,to] of changes) {
      const parts=text.split(from)
      assert.equal(parts.length,2,path+": "+(parts.length-1)+" places match "+from)
      text=parts.join(to)
    }
    writeFileSync(at(path),text)
  }
  function part(path,pattern) {
    const found=read(path).match(pattern)
    assert.ok(found,path+": "+pattern)
    return found[0]
  }
  const method=name=>part(posts,new RegExp("^func \\(c \\*PostsController\\) "+name+"\\([^]*?^}\\n","m"))
  const imports=(path,...names)=>edit(path,["import (\n","import (\n"+names.map(name=>JSON.stringify(name)+"\n").join("")])
  function migration(name) {
    const found=readdirSync(at("db/migrate")).filter(file=>file.endsWith("_"+name+".sql"))
    assert.equal(found.length,1,name)
    return "db/migrate/"+found[0]
  }
  function fails(script,want) {
    const result=spawnSync("sh",["-ec",script],{cwd:app,encoding:"utf8"})
    const output=result.stdout+result.stderr
    assert.notEqual(result.status,0,output)
    assert.ok(output.includes(want),"expected "+want+"\n"+output)
    return output
  }
  // Make the mistake that a page suggests, and expect the failure it promises.
  function breaks(path,from,to,script,want) {
    const text=read(path)
    edit(path,[from,to])
    fails(script,want)
    writeFileSync(at(path),text)
  }

  function addAuthors([column,backfill,migrate,field,assign,load,own,find,owner,destroy,owns,buttons,test,runTest,all]) {
    sh("go test ./web")
    sh(column)
    edit(migration("add_user_to_posts"),['ALTER TABLE "posts" ADD COLUMN "user_id" INTEGER NOT NULL REFERENCES "users" (id);\n',backfill])
    sh(migrate)
    edit("domain/post/input.go",["type Input struct {\n","type Input struct {\n"+field],
      ["domain.Post) domain.Post {\n","domain.Post) domain.Post {\n"+assign],
      ["row, err := domain.Posts.Where(domain.Posts.ID.Eq(id)).First(ctx, tx)\n",load])
    edit(posts,[method("find"),own])
    edit(posts,["	return c.find(ctx, id)\n",find],["domain.Post{}, c.Request)\n","domain.Post{}, c.Request)\n"+owner],
      ["	_, err := domain.Posts.Destroy(ctx, c.DB, id)\n",destroy])
    append(posts,owns)
    const page=read(show)
    assert.ok(page.includes("{{ LinkTo("))
    write(show,page.slice(0,page.indexOf("{{ LinkTo("))+buttons)
    write("web/authors_test.go",test)
    sh(runTest)
    breaks(posts,"DestroyWhere(ctx, c.DB, c.own(), id)","Destroy(ctx, c.DB, id)",runTest,"returned 303, want 404")
    sh(all)
  }

  function addDrafts([column,backfill,migrate,visible,pages,publish,member,button,row,test,runTest,all,press]) {
    sh(column)
    const added='ADD COLUMN "published_at" DATETIME;\n'
    edit(migration("add_published_at_to_posts"),[added,added+backfill])
    sh(migrate)
    sh("bin/grail db:rollback && bin/grail db:migrate")
    const own=method("own")
    edit(posts,[own,own+"\n"+visible])
    edit(posts,[method("Show"),""],[method("Index"),pages])
    imports(posts,"time")
    append(posts,publish)
    edit(posts,["web.Methods[*PostsController]{\n","web.Methods[*PostsController]{\n"+member])
    edit(show,["{% if view.Owns(data) %}\n","{% if view.Owns(data) %}\n"+button])
    const index="web/views/posts/index.html.grail"
    edit(index,[part(index,/.*for row in data\.Rows.*\n/),row])
    write("web/drafts_test.go",test)
    sh(runTest)
    breaks(posts,"c.visible().Where(","domain.Posts.Where(",runTest,"returned 200, want 404")
    const output=fails(all,"returned 404, want 200")
    assert.deepEqual(output.match(/--- FAIL: \w+/g),["--- FAIL: TestAuthors"])
    const path=part("web/authors_test.go",/\tpath := .*\n/)
    edit("web/authors_test.go",[path,path+press])
    sh(all)
  }

  function addComments([model,columns,migrate,input,type,forms,actions,save,remove,member,skip,view,test,all]) {
    sh(model)
    const table=migration("create_comments")
    edit(table,[part(table,/ *"post_id".*\n *"author".*\n *"body".*\n/),columns])
    sh(migrate)
    write("domain/comment/input.go",input)
    imports(posts,"example.com/blog/domain/comment")
    const postForms=part(posts,/var postForms.*\n/)
    edit(posts,["var postFields",type+"\nvar postFields"],[part(posts,/\tshow := .*\n/),""],[postForms,postForms+forms],
      [method("Show"),actions+"\n"+save+"\n"+remove],[part(posts,/\s*Member: .*\n/),"\n"+member],[part(posts,/\s*\{Skip.*\n/),"\n"+skip])
    edit(show,["view.Owns(data)","view.Owns(data.Post)"])
    append(show,view)
    write("web/blog_comments_test.go",test)
    sh("gofmt -w web domain")
    sh(all)
    const guard="post, err := c.read(ctx, id)\n\tif err != nil {\n\t\treturn nil, err"
    breaks(posts,guard,guard.replace("c.read(ctx, id)","domain.Posts.Find(ctx, c.DB, id)"),all,"returned 303, want 404")
  }

  function addLiveComments([install,stream,declare,change,save,remove,listen,setup,test,runTest,all]) {
    sh(install)
    const streams="web/streams/streams.go"
    edit(streams,["	*turbo.Streams[int64]\n","	*turbo.Streams[int64]\n"+stream],["	return s, nil\n",declare])
    append(posts,change)
    edit(posts,[method("Comment").match(/^\tsaved, err := f\.Save[^]*?^\t}\)\n/m)[0],save],
      [method("RemoveComment").match(/^\tif _, err := domain\.Comments\.Destroy[^]*?^\t}\n/m)[0],remove])
    const page=read(show)
    edit(show,[page.slice(page.indexOf("{% for comment in data.Comments %}"),page.indexOf("{% FormWith(data.Form)")),listen])
    // Use the installed Playwright. Only the generator writes to the blog.
    const [generate,...installs]=setup.trim().split("\n")
    assert.deepEqual(installs,["npm --prefix browser install","npm --prefix browser exec playwright install chromium"])
    sh(generate)
    symlinkSync(dirname(process.env.GRAIL_PLAYWRIGHT),at("browser/node_modules"))
    write("browser/comments.spec.ts",test)
    sh("gofmt -w web")
    sh(runTest)
    breaks(posts,'return c.Streams.Comments.For(post).Reload(ctx, tx, "comments")',"return nil",runTest,"Saw two today.")
    sh(all)
  }

  async function addSubscribers([model,columns,migrate,record,controller,route,form,leave,link,jobs,announce,html,text,mail,send,handler,publish,
    serve,test,all,serveWithoutMail,failures,retry]) {
    sh(model)
    edit(migration("create_subscribers"),['    "email" TEXT,\n    "token" TEXT,\n',columns])
    sh(migrate)
    write("domain/subscribers.go",record)
    write("web/controllers/subscribers/subscribers_controller.go",controller)
    imports("web/resources.go","example.com/blog/web/controllers/subscribers")
    edit("web/resources.go",["	// grail:resources\n",route+"	// grail:resources\n"])
    write("web/views/subscribers/new.html.grail",form)
    write("web/views/subscribers/show.html.grail",leave)
    append("web/views/posts/index.html.grail",link)
    sh(jobs)
    const announcer="domain/announce_post_job.go", sender="domain/send_post_job.go", queues="cmd/worker/queues.go"
    edit(announcer,[part(announcer,/^\/\/ Run does[^]*?^}\n/m),announce])
    write("domain/post_mailer/post.html.grail",html)
    write("domain/post_mailer/post.text.grail",text)
    write("domain/post_mailer.go",mail)
    imports(sender,"database/sql","errors","fmt","github.com/mbriggs/grail/mailer")
    edit(sender,[part(sender,/^\/\/ SendPostJob holds[^]*?^func \(j SendPostJob\) Run[^]*?^}\n/m),send])
    imports(queues,"cmp","os")
    edit(queues,[part(queues,/.*SendPostJob.*\n/),handler])
    edit(posts,[method("Publish").match(/^\tp := domain\.Posts\n[^]*?^\t}\n/m)[0],publish])
    write("web/subscribers_test.go",test)
    sh("gofmt -w web domain cmd")
    sh(all)
    breaks(sender,part(sender,/^\treturn job\.Once[^]*?^\t}\)\n/m),"	return j.Deliver(ctx, message)\n",all,"sent it again 3")
    await sendMail(serve,serveWithoutMail,failures,retry)
  }

  // Send a post with a real worker, then publish during an outage and retry the job.
  async function sendMail(serve,serveWithoutMail,failures,retry) {
    const context=await browser.newContext()
    const page=await context.newPage()
    page.setDefaultTimeout(10000)
    const mail=()=>readdirSync(at("tmp/mail")).filter(name=>name.endsWith(".eml"))
    async function until(what,done) {
      for (let i=0;i<150;i++) {
        const found=done()
        if (found) return found
        await delay(200)
      }
      assert.fail(what)
    }
    async function publish(address,title) {
      await page.goto(address+"/posts/new")
      await page.getByLabel("Title").fill(title)
      await page.getByLabel("Body").fill("Two pairs by the weir.")
      await page.getByRole("button",{name:"Save post"}).click()
      await page.getByRole("button",{name:"Publish"}).click()
      await page.getByRole("button",{name:"Publish"}).waitFor({state:"detached"})
    }
    const environment={...process.env}
    for (const name of ["MAIL_OUTBOX","SMTP_ADDRESS"]) delete environment[name]
    const session=(script,visit)=>withServer(script,visit,app,environment,{detached:true})
    await session(serve,async address=>{
      await page.goto(address+"/subscribers/new")
      await page.getByLabel("Email address").fill("cy@example.org")
      await page.getByRole("button",{name:"Email me new posts"}).click()
      await page.goto(address+"/session/new")
      await page.getByLabel("Email address").fill("ada@example.org")
      await page.getByLabel("Password").fill(password)
      await page.getByRole("button",{name:"Sign in"}).click()
      await page.getByLabel("Email address").waitFor({state:"detached"})
      await publish(address,"Herons")
      await until("the subscriber got no mail",()=>mail().length===1)
      assert.match(readFileSync(join(at("tmp/mail"),mail()[0]),"utf8"),/^To: .*cy@example\.org/m)
    })
    const failed=/failure-\d+-\d+/
    assert.match(retry,failed)
    let failure
    await session(serveWithoutMail,async address=>{
      await publish(address,"Ducks")
      failure=await until("the job didn't fail",()=>{
        // A reader waits six minutes for the fifth attempt.
        execFileSync("sqlite3",["-cmd",".timeout 5000",at("db/development.sqlite3"),"UPDATE grail_jobs_pending SET available_at=0 WHERE token IS NULL AND failed_at IS NULL AND attempts>0"])
        const output=execFileSync("sh",["-ec",failures],{cwd:app,encoding:"utf8",env:environment})
        if (failed.test(output)) assert.ok(output.includes("mailer: no delivery is configured"),output)
        return output.match(failed)?.[0]
      })
    })
    run(app,failures.split("\n")[0]+"\n"+retry.replace(failed,failure),environment)
    await session(serve,()=>until("the missing mail didn't arrive",()=>mail().length===2))
    await context.close()
  }

  async function deploy([limits,limitComments,limitSignUp,test,all,build,settings,key,check,...server]) {
    imports("web/routes.go","github.com/mbriggs/grail/cache/memory")
    edit("web/routes.go",["	app := application(db)\n","	app := application(db)\n"+limits])
    const skip=part(posts,/\s*\{Skip.*\n/)
    edit(posts,[skip,skip+limitComments])
    const subscribers="web/controllers/subscribers/subscribers_controller.go"
    imports(subscribers,"time")
    edit(subscribers,['{{Skip: "sign_in"}}','{\n{Skip: "sign_in"},\n'+limitSignUp+"}"])
    write("web/limits_test.go",test)
    sh("gofmt -w web")
    sh(all)
    sh("go vet ./...")
    sh("bin/grail lint")

    sh(build)
    const folder=join(app,"../blog-build"), data=join(app,"../data")
    const programs=readdirSync(folder)
    // The server commands need Linux, root and a domain. Check that they name what was built.
    const remote=server.join("\n")
    for (const name of programs) assert.ok(remote.includes("blog-build/"+name+" "),name)
    for (const [,name] of remote.matchAll(/\/srv\/blog\/([\w-]+)/g)) assert.ok(programs.includes(name),name)
    for (const script of server.filter(block=>/^(sudo|as_blog)/.test(block))) execFileSync("bash",["-n"],{input:script})

    const target="export GOOS=linux GOARCH=amd64\n"
    assert.ok(build.includes(target))
    rmSync(folder,{recursive:true})
    sh(build.replace(target,""))
    mkdirSync(data)
    const secret=()=>execFileSync("sh",["-ec",key],{encoding:"utf8"}).trim()
    const file=join(folder,"blog.env")
    const ready=settings.replace("SECRET_KEY_BASE=replace-me",()=>"SECRET_KEY_BASE="+secret()).replace("RESET_KEY=replace-me",()=>"RESET_KEY="+secret())
    writeFileSync(file,ready)
    // A production server gets its settings only from this file.
    const clean=Object.fromEntries(["PATH","HOME","GOWORK","GOCACHE","GOMODCACHE","GOPATH","GOFLAGS"].filter(name=>process.env[name]).map(name=>[name,process.env[name]]))
    assert.ok(run(app,check,clean).includes("Deployment settings passed."))
    writeFileSync(file,ready.replace("/var/lib/blog",data).replace("127.0.0.1:3000","127.0.0.1:0"))
    const production=(command,input)=>execFileSync("sh",["-ec","set -a; . ../blog-build/blog.env; ../blog-build/"+command],{cwd:app,env:clean,input,encoding:"utf8"})
    production("migrate")
    production("create-user you@example.org",password+"\n")
    production("worker check")
    await withServer("set -a; . ../blog-build/blog.env; exec ../blog-build/server",async address=>{
      const proxied={"X-Forwarded-Proto":"https","X-Forwarded-For":"192.0.2.1"}
      const status=(path,headers={})=>Number(execFileSync("curl",["-s","-o","/dev/null","-w","%{http_code}",
        ...Object.entries(headers).flatMap(([name,value])=>["-H",name+": "+value]),address+path],{encoding:"utf8"}))
      assert.equal(status("/ready"),200)
      assert.equal(status("/posts",{...proxied,Host:"blog.example.org"}),200)
      assert.equal(status("/posts",{...proxied,Host:"other.example"}),403)
      assert.equal(status("/posts",{...proxied,Host:"blog.example.org","X-Forwarded-Proto":"http"}),403)
      production("grail db:backup "+join(data,"backup-1.sqlite3"))
    },app,clean)
    assert.match(sh("bin/grail db:migrate:status --sqlite ../data/backup-1.sqlite3"),/create_subscribers/)
  }

  addAuthors(authors)
  addDrafts(chapter("blog-drafts",13))
  addComments(chapter("blog-comments",14))
  addLiveComments(chapter("blog-live",11))
  await addSubscribers(chapter("blog-subscribers",23))
  await deploy(chapter("blog-deploy",20))

  // The subject guides start from the finished blog. Several change the same files, so they get copies.
  const copy=name=>{
    cpSync(app,app+name,{recursive:true})
    return app+name
  }
  const other=copy("-records")
  checkRecords(other,{chapter,run})
  checkQueries(other,{chapter,run})
  for (const guide of ["routes", "controllers", "pages", "forms", "rich-text", "updates", "assets", "dates", "relations", "modules", "validation", "transactions", "reports", "postgresql", "errors", "services", "api", "agents", "sign-in", "accounts", "jobs", "email", "receiving", "push", "files", "caching", "testing", "commands", "security", "production", "backup", "upgrades"]) {
    const {check}=await import("./subjects/"+guide+".mjs")
    await check(copy("-"+guide),{chapter,run,browser,withServer})
  }
  checkDatabase(app,{chapter,run})
}
