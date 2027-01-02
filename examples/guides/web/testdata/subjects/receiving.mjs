import assert from "node:assert/strict"
import {pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit}=tools(app,run)
  const code=pick(chapter("receiving",8))
  sh(code("generate install mailbox"))
  edit("web/routes.go",'	public.Handle("GET /cable"',"	"+code('"/inbound"')+'	public.Handle("GET /cable"')
  write("web/routes.go",read("web/routes.go").replace("import (",'import (\n\t"github.com/mbriggs/grail/mailbox"'))
  write("domain/receive_mail.go",code("package domain"))
  write("cmd/worker/queues.go",read("cmd/worker/queues.go").replace("import (",'import (\n\t"context"\n\t"time"\n\t"github.com/mbriggs/grail/mailbox"')
    .replace("	// grail:jobs",code("inbox, err")+code("PurgeBatch")+"	// grail:jobs"))
  write("domain/tries/receiving_test.go",`package tries

import (
	"testing"

	"example.com/blog/domain"
	"example.com/blog/internal/testapp"
	"github.com/mbriggs/grail/mailbox"
)

${code("func TestReceiveMail")}`)
  sh("go mod tidy && gofmt -w domain web cmd && go vet ./... && grail lint && go test -count=1 -v ./domain ./domain/tries -run 'TestReceiveMail' && go run ./cmd/worker check")
  sh("sqlite3 db/development.sqlite3 \""+code("WHERE status").trim()+"\"")
  write("web/inbound_test.go",`package web_test

import (
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"example.com/blog/web"
	"github.com/mbriggs/grail/mailbox"
	"example.com/blog/domain"
)

func TestInbound(t *testing.T) {
	db := requestDB(t)
	t.Setenv("RELAY_PASSWORD", "a long password")
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	config := filepath.Join(t.TempDir(), "relay")
	if err := os.WriteFile(config, []byte("user = \\"actionmailbox:a long password\\"\\ninsecure\\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	script, err := io.ReadAll(strings.NewReader(os.Getenv("RELAY_COMMAND")))
	if err != nil {
		t.Fatal(err)
	}
	command := strings.NewReplacer("/etc/blog-relay", config, "https://blog.example.org", server.URL).Replace(string(script))
	relay := exec.CommandContext(t.Context(), "sh", "-ec", command)
	relay.Stdin = strings.NewReader("From: ada@example.org\\r\\nTo: letters@example.org\\r\\nContent-Type: multipart/mixed; boundary=b\\r\\n\\r\\n--b\\r\\n\\r\\nHello\\r\\n--b\\r\\nContent-Type: image/png\\r\\nContent-Disposition: attachment; filename=heron.png\\r\\n\\r\\n" + strings.Repeat("a", 3<<20) + "\\r\\n--b--\\r\\n")
	if out, err := relay.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if worked, err := (mailbox.Router{}).ProcessOne(t.Context(), db, domain.ReceiveMail); err != nil || !worked {
		t.Fatal(worked, err)
	}
	if n, err := domain.Letters.Count(t.Context(), db); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
`)
  const command=code("curl --fail").trim()
  assert.ok(!command.includes("'"))
  sh("RELAY_COMMAND='"+command+"' go test -count=1 -v ./web -run '^TestInbound$'")
}
