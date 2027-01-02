import assert from "node:assert/strict"
import {readFileSync} from "node:fs"
import {pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,write,edit}=tools(app,run)
  const code=pick(chapter("accounts",10))
  const queues="cmd/worker/queues.go", resources="web/resources.go"
  write("domain/accounts.go",code("type Accounts struct"))
  write("domain/account_mail_job.go",code("const AccountMailQueue"))
  edit(queues,"\t// grail:jobs\n",code("domain.AccountMailJob{\n\t\tDB")+"\t// grail:jobs\n")
  write("web/controllers/accounts_controller.go",code("type AccountsController struct"))
  write("web/views/accounts/new.html.grail",code('Title("Sign up")'))
  write("web/views/accounts/confirm.html.grail",code('Title("Confirm your address")'))
  write("web/views/accounts/show.html.grail",code('Title("Settings")'))
  edit(resources,"\t// grail:resources\n",code("controllers.Accounts(app, links)")+"\t// grail:resources\n")
  edit(resources,"import (\n",'import (\n"os"\n"example.com/blog/domain"\n')
  write("web/accounts_test.go",code("func TestAccounts"))
  for (const [path,name] of [["domain/accounts_rules_test.go","accounts_rules"],["web/accounts_limit_test.go","accounts_pages"]])
    write(path,readFileSync(new URL(`${name}_test.go.txt`,import.meta.url),"utf8"))
  sh("gofmt -w web domain cmd && bin/grail lint && go vet ./domain ./web ./cmd/worker && go test -count=1 ./domain ./web ./cmd/worker")

  // The settings have to be enough for the worker too.
  const settings=code("export RESET_KEY")
  assert.ok(settings.endsWith("grail server --worker ./cmd/worker\n"))
  sh(settings.replace("grail server --worker ./cmd/worker\n","grail db:prepare\nGRAIL_SQLITE_PATH=\"$PWD/db/development.sqlite3\" go run ./cmd/worker check\n"))
}
