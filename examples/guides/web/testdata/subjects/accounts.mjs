import assert from "node:assert/strict"
import {pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,edit}=tools(app,run)
  const code=pick(chapter("accounts",7))
  const controller="web/controllers/accounts_controller.go", tests=code("go test ./domain")
  sh(code("generate accounts")+"bin/grail lint && go vet ./... && "+tests.replace("go test","go test -count=1"))

  // The settings have to be enough for the worker too.
  const settings=code("export RESET_KEY"), server="grail server --worker ./cmd/worker\n"
  assert.ok(settings.endsWith(server))
  sh(settings.replace(server,"grail db:prepare\nGRAIL_SQLITE_PATH=\"$PWD/db/development.sqlite3\" go run ./cmd/worker check\n"))

  edit(controller,"const AllowSignUp = false\n",code("AllowSignUp = true"))
  const page="web/views/session/new.html.grail", heading="<h2>Sign in</h2>\n"
  edit(page,heading,heading+code("Create an account"))
  sh(code("model Welcome"))
  edit("domain/accounts.go","\t\tsession, err := startSession(ctx, tx, user, previous)\n",code("Welcomes.Create")+"\t\tsession, err := startSession(ctx, tx, user, previous)\n")
  sh("gofmt -w domain web && bin/grail lint && "+tests.replace("go test","go test -count=1"))
}
