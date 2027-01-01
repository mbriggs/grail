import assert from "node:assert/strict"
import {spawn} from "node:child_process"
import {once} from "node:events"
import {pick, tools} from "./tools.mjs"

const logo=Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==","base64")

export async function check(app,{chapter,run}) {
  const {sh,read,write,edit}=tools(app,run)
  const code=pick(chapter("email",15))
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

  const worker="cmd/worker/main.go", open=read(worker).match(/^func openMail\(\)[^]*?^}\n/m)
  assert.ok(open,"openMail")
  edit(worker,open[0],code("OpenDeliveryThrough"))
  write("cmd/worker/service_test.go",sentThrough)
  const has=read(worker)
  imports(worker,...["context","fmt","net/http","net/url","strings","time","github.com/mbriggs/grail/job"].filter(name=>!has.includes(JSON.stringify(name))))
  sh("gofmt -w cmd/worker && go vet ./cmd/worker && go test -run '^TestService$' -v ./cmd/worker")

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

// sentThrough runs the worker's own openMail against a pretend service.
const sentThrough=`package main

import (
	"net/http"
	"net/http/httptest"
	"net/mail"
	"strings"
	"testing"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
)

func TestService(t *testing.T) {
	status, got := 200, ""
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		got = strings.Join(r.PostForm["to"], " ") + r.Header.Get("Authorization")
		if !strings.Contains(r.PostFormValue("message"), "Subject: Hi") {
			t.Error("no message")
		}
		w.WriteHeader(status)
	}))
	defer service.Close()
	for key, value := range map[string]string{"MAIL_OUTBOX": "", "SMTP_ADDRESS": "", "GRAIL_ENV": "staging", "MAIL_ONLY_TO": "", "MAIL_SERVICE_URL": service.URL, "MAIL_SERVICE_KEY": "key"} {
		t.Setenv(key, value)
	}
	if _, err := openMail(); err == nil || !strings.Contains(err.Error(), "MAIL_ONLY_TO") {
		t.Fatal(err)
	}
	t.Setenv("MAIL_ONLY_TO", "ada@example.org")
	delivery, err := openMail()
	if err != nil {
		t.Fatal(err)
	}
	m := mailer.Message{ID: "1@example.org", From: mail.Address{Address: "blog@example.org"}, To: []mail.Address{{Address: "ada@example.org"}, {Address: "zoe@example.net"}}, Subject: "Hi", Body: "Hi"}
	for _, want := range []struct{ status int; fails, again bool }{{200, false, false}, {422, true, true}, {502, true, false}} {
		status, got = want.status, ""
		err := delivery.Send(t.Context(), m)
		if (err != nil) != want.fails || err != nil && job.IsNotApplied(err) != want.again || got != "ada@example.orgBearer key" {
			t.Error(want, got, err)
		}
	}
	t.Setenv("MAIL_SERVICE_KEY", "")
	if _, err := openMail(); err == nil || !strings.Contains(err.Error(), "MAIL_SERVICE_KEY") {
		t.Error(err)
	}
}
`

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
