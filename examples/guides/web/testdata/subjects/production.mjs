import assert from "node:assert/strict"
import {execFileSync} from "node:child_process"
import {pick, tools} from "./tools.mjs"

export async function check(app,{chapter,run}) {
  const {sh,read,write,edit,at}=tools(app,run)
  const code=pick(chapter("production",14))
  const env='export GRAIL_SQLITE_PATH="$PWD/db/development.sqlite3" GRAIL_ENV=development\n'
  const refuses=(script,message)=>{
    let output
    try { execFileSync("sh",["-ec",script+" 2>&1"],{cwd:app,encoding:"utf8"}) }
    catch (error) { output=error.stdout }
    assert.match(output ?? "it started",message)
  }

  // These need a Linux server with systemd and Caddy. Check the order, and the names they share with the page before.
  const release=code("sudo mkdir -p /srv/blog-next")
  const order=["blog-build/server","db:backup","/srv/blog-next/migrate\n","worker check","/srv/blog/* /srv/blog-previous/","/srv/blog-next/* /srv/blog/","systemctl restart","/ready"].map(step=>release.indexOf(step))
  assert.ok(order.every((place,i)=>place>=0 && (i===0 || place>order[i-1])),"the order of a release")
  assert.match(code("lb_try_duration"),/reverse_proxy 127\.0\.0\.1:3000/)
  assert.match(code("sudo install /srv/blog-previous/* /srv/blog/"),/systemctl restart blog blog-worker/)
  assert.match(code("journalctl"),/-u blog -u blog-worker/)
  assert.match(code("OnCalendar="),/Persistent=true/)

  // systemd turns $$ into $ and %% into %.
  const nightly=code("Type=oneshot").match(/^ExecStart=\/bin\/sh -c '(.*)'$/m)
  assert.ok(nightly,"the nightly copy")
  sh(env+nightly[1].replaceAll("$$","$").replaceAll("%%","%").replace("/srv/blog/grail","grail").replace("/var/lib/blog",".")+"\nls nightly-*.sqlite3")
  for (const line of code("jobs:processes").trim().split("\n")) sh(env+line.replace("as_blog /srv/blog/grail","grail"))

  // The previous version still starts when the database is ahead of it.
  sh("go build -o tmp/previous-worker ./cmd/worker && grail generate migration AddNoteToPosts note:text && grail db:migrate")
  sh(env+"tmp/previous-worker check")

  // A copy from another environment starts only once it's relabeled, and mails only to the list.
  const staging="set -a\n"+code("GRAIL_ENV=staging")+'GRAIL_SQLITE_PATH="$PWD/staging.sqlite3"\nSMTP_ADDRESS=smtp.example.org\nset +a\n'
  sh(env+"grail db:backup staging.sqlite3")
  refuses(staging+"go run ./cmd/worker check",/belongs to environment .*development/)
  execFileSync("sqlite3",[at("staging.sqlite3"),code("UPDATE grail_metadata")])
  sh(staging+"go run ./cmd/worker check")
  refuses(staging+"unset MAIL_ONLY_TO\ngo run ./cmd/worker check",/MAIL_ONLY_TO/)

  write("internal/alert/alert.go",code("package alert"))
  const serve=read("main.go").match(/^\treturn web\.Serve\(.*\n/m)
  assert.ok(serve,"the server's last line")
  edit("main.go",serve[0],code("BaseContext:"))
  edit("main.go","import (\n",'import (\n"net"\n"example.com/blog/internal/alert"\n')
  const worker="cmd/worker/main.go"
  edit(worker,"\treturn runtime.Run(",code("\tctx = alert.Watch(ctx)\n")+"\treturn runtime.Run(")
  edit(worker,"import (\n",'import (\n"example.com/blog/internal/alert"\n')
  write("internal/alert/alert_test.go",`package alert_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"example.com/blog/internal/alert"
	"github.com/mbriggs/grail/web"
)

func TestWatch(t *testing.T) {
	var sent []string
	chat := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sent = append(sent, string(body))
	}))
	defer chat.Close()
	t.Setenv("ALERT_URL", chat.URL)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /broken", func(w http.ResponseWriter, r *http.Request) { web.Failure(w, r, errors.New("private words")) })
	handler, err := web.App{}.Handler(mux)
	if err != nil {
		t.Fatal(err)
	}
	ctx := alert.Watch(t.Context())
	for range 3 {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "GET", "/broken", nil))
	}
	if len(sent) != 1 || !strings.Contains(sent[0], "GET /broken") || strings.Contains(sent[0], "private words") {
		t.Fatal(sent)
	}
}
`)

  edit("web/routes.go","\tapp.Limits = memory.NewCounters(16 << 20)\n","\t"+code("app.Limits ="))
  edit("web/routes.go",'"github.com/mbriggs/grail/cache/memory"','"github.com/mbriggs/grail/cache"')
  sh("grail generate install cache && gofmt -w main.go web internal cmd")
  // The browser tests have their own guide, and take too long to repeat here.
  const upgrade=code("grail generate install job cable")
  assert.ok(upgrade.endsWith("bin/browser\n"))
  sh(upgrade.replace("bin/browser\n","bin/grail lint\n"))
}
