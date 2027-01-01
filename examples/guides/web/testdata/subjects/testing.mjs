import assert from "node:assert/strict"
import {pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,write}=tools(app,run)
  const code=pick(chapter("testing",11))
  const end=(test,more)=>test.trimEnd().slice(0,-1)+more+"}\n"
  write("domain/post/input_test.go",end(code("func TestInput"),code("old, err")+"\tif err != nil || old.ID == 0 {\n\t\tt.Fatal(err)\n\t}\n")
    .replace("import (\n",'import (\n"time"\n'))
  write("web/edit_test.go",end(code("func TestEditPost"),code("ben.FormValues")))
  write("web/publish_test.go",code("func TestPublish"))
  write("browser/edit.spec.ts",code("an author corrects"))
  sh("gofmt -w web domain && go test -count=1 ./domain/post ./web && "+code("bin/browser edit"))
  const checks=code("grail fmt --check .")
  assert.ok(checks.startsWith("grail db:prepare\n"),"a fresh checkout has no database")
  sh("grail db:prepare && grail db:generate --check")
}
