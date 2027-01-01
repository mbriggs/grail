import assert from "node:assert/strict"
import {spawn} from "node:child_process"
import {once} from "node:events"
import {pick, tools} from "./tools.mjs"

const logo=Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==","base64")

export async function check(app,{chapter,run}) {
  const {sh,read,write,edit}=tools(app,run)
  const code=pick(chapter("email",14))
  const mailer="domain/post_mailer.go", html="domain/post_mailer/post.html.grail", routes="web/routes.go", previews="cmd/mailers/main.go"
  const imports=(path,...names)=>edit(path,"import (\n","import (\n"+names.map(name=>JSON.stringify(name)+"\n").join(""))

  edit(mailer,"\tFrom   string\n","\tFrom   string\n"+code("Files fs.FS"))
  imports(mailer,"io/fs")
  edit(mailer,'\tviews, err := mailer.LoadViews[struct{}, postMail](postFiles, "post_mailer/post")\n',code("files = m.Files"))
  const reset=read(previews).match(/^.*"Password reset".*\n/m)
  assert.ok(reset,"the password preview")
  edit(previews,reset[0],reset[0]+code('"New post"'))

  const layout=code("Sent by the blog, blog.example.org")
  write("domain/layouts/mailer.html.grail",layout)
  edit(mailer,"//go:embed post_mailer/*.grail\n",code("layouts/*.grail"))
  edit("domain/password_mailer.go","//go:embed password_mailer/*.grail\n",code("layouts/*.grail").replace("post_mailer","password_mailer"))

  write("domain/post_mailer/logo.png",logo)
  edit(mailer,"var postFiles embed.FS\n","var postFiles embed.FS\n\n"+code("var logo []byte"))
  edit(mailer,"\tLink, Unsubscribe string\n","\tLink, Unsubscribe string\n\tLogo mailer.Attachment\n")
  const end=read(mailer).match(/^\tpage := postMail\{[^]*?(?=^}\n)/m)
  assert.ok(end,"the end of Message")
  edit(mailer,end[0],code("mailer.Inline(").replace(/^(?=.)/gm,"\t"))
  write(html,code("data.Logo.URL()")+read(html))
  edit(mailer,"\treturn views.Render(struct{}{}, page, message)\n",code("List-Unsubscribe-Post")+"\treturn views.Render(struct{}{}, page, message)\n")

  imports(routes,"example.com/blog/domain","github.com/mbriggs/grail/report")
  edit(routes,'\tpublic.Handle("GET /cable", app.Streams)\n','\tpublic.Handle("GET /cable", app.Streams)\n'+code("POST /unsubscribe/{token}"))
  write("domain/post_mailer_test.go",code("func TestPostMailer"))
  write("web/unsubscribe_test.go",code("func TestUnsubscribe"))
  sh("gofmt -w domain web cmd && go vet ./domain ./web ./cmd/... && bin/grail lint")
  sh(code("go test ./domain ./web"))

  sh("go build -o tmp/mailers ./cmd/mailers")
  assert.equal(code("go run ./cmd/mailers"),"go run ./cmd/mailers\n")
  await previewed(app,async address=>{
    const index=await (await fetch(address)).text()
    assert.match(index,/New post/)
    assert.match(index,/Password reset/)
    const link=[...index.matchAll(/href="([^"]+)"/g)].map(found=>found[1].replaceAll("&amp;","&")).find(href=>/New.post/.test(decodeURIComponent(href)) && /html/.test(href))
    assert.ok(link,index)
    const show=async ()=>(await fetch(new URL(link,address))).text()
    const page=await show()
    assert.match(page,/Herons/)
    assert.match(page,/data:image\/png;base64/)
    assert.match(page,/Sent by the blog/)
    edit(html,"Read it on the blog","Read about it")
    assert.match(await show(),/Read about it/)
  })
}

// previewed starts the previews, and reads their address from the log.
async function previewed(app,use) {
  const server=spawn("tmp/mailers",{cwd:app,stdio:["ignore","pipe","pipe"]})
  try {
    let log=""
    const address=await new Promise((found,failed)=>{
      const read=text=>{
        log+=text
        const match=log.match(/http:\/\/[\d.:]+\//)
        if (match) found(match[0])
      }
      server.stdout.on("data",read)
      server.stderr.on("data",read)
      server.once("exit",()=>failed(new Error(log)))
    })
    await use(address)
  } finally {
    const gone=once(server,"exit")
    server.kill()
    await gone
  }
}
