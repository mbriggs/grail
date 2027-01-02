import assert from "node:assert/strict"
import {method, pick, tools} from "./tools.mjs"

export async function check(app,{chapter,run,browser,withServer}) {
  const {sh,read,write,edit,migration,sql}=tools(app,run)
  const code=pick(chapter("push",16))
  write("cmd/push-keys/main.go",code("webpush.GenerateKey()\n\tif err != nil {\n\t\tpanic"))
  const keys=Object.fromEntries(run(app,"go run ./cmd/push-keys").trim().split("\n").map(line=>line.split("=")))
  sh(code("generate model Device"))
  const file=migration("create_devices")
  write(file,read(file).replace(/^(    "(?:endpoint|p256dh|auth)" TEXT)(?! NOT NULL)/gm,"$1 NOT NULL"))
  sh("cat "+file+" && grail db:migrate")
  write("domain/push.go",code("var PushServices")+"\n"+code("func PushToUser"))
  write("web/controllers/devices/devices_controller.go",code("package devices"))
  edit("web/resources.go","	// grail:resources","	"+code('Resources("devices"')+"	// grail:resources")
  edit("web/resources.go","import (",'import (\n\t"example.com/blog/web/controllers/devices"')
  write("web/assets/controllers/push_controller.js",code("class extends Controller"))
  write("web/views/session/show.html.grail",read("web/views/session/show.html.grail")+code("push#enable"))
  const base="web/controllers/application_controller.go"
  write(base,read(base).replace("import (",'import (\n\t"os"')+"\n"+code("PushKey() string"))
  write("web/service-worker.js",code('addEventListener("push"'))
  edit("web/views.go","//go:embed all:views assets\n",code("//go:embed"))
  edit("web/routes.go",'	public.Handle("GET /cable"',code('"GET /service-worker.js"')+'	public.Handle("GET /cable"')
  edit("web/routes.go",'Scripts: []string{"/assets/"}','Scripts: []string{"/assets/"}, Worker: "/service-worker.js"')
  sh(code("generate job domain PushAlert"))
  const job="domain/push_alert_job.go"
  let text=read(job)
  text=text.replace(method(text,"PushAlertJob","Run"),code("j PushAlertJob) Run"))
    .replace(/type PushAlertJob struct \{/,"$&\n\tSender *webpush.Sender\n\tServices webpush.Providers")
    .replace("import (",'import (\n\t"database/sql"\n\t"encoding/json/v2"\n\t"errors"\n\t"time"\n\t"github.com/mbriggs/grail/webpush"')
  write(job,text)
  text=read("cmd/worker/queues.go")
  const added=text.match(/^.*domain\.PushAlertJob\{DB: db\}.*$/m)[0]
  write("cmd/worker/queues.go",text.replace(added,code("sender, err := webpush.New(os.Getenv")).replace("import (",'import (\n\t"fmt"\n\t"github.com/mbriggs/grail/webpush"'))
  write("domain/tries/push_test.go",`package tries

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/internal/testapp"
	"github.com/mbriggs/grail/publichttp"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/webpush"
)

${code("func TestPushAlertJob")}
func TestPushToUser(t *testing.T) {
	ctx, db := t.Context(), testapp.Records(t)
	user, err := domain.CreateUser(ctx, db, "ada@example.org", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"phone", "laptop", "phone"} {
		if _, err := domain.AddDevice(ctx, db, domain.Device{UserID: user.ID, Endpoint: "https://web.push.apple.com/" + name, P256dh: "k", Auth: "a"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := domain.AddDevice(ctx, db, domain.Device{UserID: user.ID, Endpoint: "https://example.org/", P256dh: "k", Auth: "a"}); !errors.Is(err, domain.ErrPushService) {
		t.Fatal(err)
	}
	err = db.Transaction(ctx, func(tx record.Tx) error {
		return domain.PushToUser(ctx, tx, user.ID, domain.PushAlertArgs{Title: "Hello"})
	})
	stats, err2 := domain.PushAlertQueue.Stats(ctx, db)
	if err != nil || err2 != nil || stats.Ready != 2 {
		t.Fatal(stats, err, err2)
	}
}
`)
  sh("go mod tidy && gofmt -w domain web cmd && go vet ./... && grail lint && go test -count=1 -v ./domain/tries -run 'TestPush'")
  sh("PUSH_PRIVATE_KEY="+keys.PUSH_PRIVATE_KEY+" go run ./cmd/worker check")

  // Turn notifications on in a browser. Only the push service itself is a stand-in.
  await withServer("PUSH_PUBLIC_KEY="+keys.PUSH_PUBLIC_KEY+" exec grail server",async address=>{
    // The headless shell refuses notifications.
    const full=await browser.browserType().launch({channel:"chromium"})
    const context=await full.newContext(), tab=await context.newPage()
    await context.grantPermissions(["notifications"],{origin:address})
    tab.setDefaultTimeout(10000)
    await tab.addInitScript(()=>{
      PushManager.prototype.subscribe=async options=>{
        if (!options.userVisibleOnly || options.applicationServerKey.length<80) throw new Error("options")
        return {endpoint:"https://web.push.apple.com/tab",keys:{p256dh:"key",auth:"secret"}}
      }
    })
    await tab.goto(address+"/session/new")
    await tab.getByLabel("Email address").fill("ada@example.org")
    await tab.getByLabel("Password").fill("a long password")
    await tab.getByRole("button",{name:"Sign in"}).click()
    await tab.getByLabel("Email address").waitFor({state:"detached"})
    await tab.goto(address+"/session")
    await tab.getByRole("button",{name:"Turn on notifications"}).click()
    await tab.getByText("You’ll hear from us on this device.").waitFor()
    assert.equal(sql("SELECT endpoint FROM devices"),"https://web.push.apple.com/tab")
    const cdp=await context.newCDPSession(tab)
    const registered=new Promise(resolve=>cdp.on("ServiceWorker.workerRegistrationUpdated",({registrations})=>registrations[0] && resolve(registrations[0])))
    await cdp.send("ServiceWorker.enable")
    const registration=await registered
    // Chromium sometimes drops a notification from its list, so watch what the worker shows.
    const worker=context.serviceWorkers()[0]
    await worker.evaluate(()=>{
      const show=self.registration.showNotification.bind(self.registration)
      self.shown=[]
      self.registration.showNotification=async(title,options)=>{
        await show(title,options)
        self.shown.push([title,options.body,options.data.path].join("|"))
      }
    })
    await cdp.send("ServiceWorker.deliverPushMessage",{origin:address,registrationId:registration.registrationId,data:JSON.stringify({title:"Hello",body:"Two herons",path:"/posts"})})
    let list=[]
    for (let i=0;i<50 && !list.length;i++) { list=await worker.evaluate(()=>self.shown); await new Promise(r=>setTimeout(r,100)) }
    assert.deepEqual(list,["Hello|Two herons|/posts"])
    await full.close()
  },app)
}
