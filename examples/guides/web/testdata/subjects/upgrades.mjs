import assert from "node:assert/strict"
import {pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,at}=tools(app,run)
  const code=pick(chapter("upgrades",4))
  assert.match(run(app,code("go list -m")),/github\.com\/mbriggs\/grail/)
  sh("git init -q . && git add -A")
  sh(code("go mod tidy"))
  // The same version brings nothing new.
  assert.equal(run(app,"git diff --stat && git ls-files --others --exclude-standard -- db domain web").trim(),"")
  const fresh=at("tmp/blog-new")
  // The application's own script adds --sqlite, which an installed grail knows.
  const script=code("grail new").replace("new --sqlite","new").replaceAll("/tmp/blog-new",fresh).replace(/^diff .*$/m,line=>line+" > tmp/changes.txt || test $? -eq 1")
  sh(script+"\ngrep -q 'Only in web' tmp/changes.txt")
  sh(code("db:check").replace("grail server\n",""). replace('tmp/restored.sqlite3"','tmp/restored.sqlite3"\ngrail db:backup --sqlite db/development.sqlite3 "$GRAIL_SQLITE_PATH"'))
}
