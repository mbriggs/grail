import {pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit}=tools(app,run)
  const code=pick(chapter("agents",5))
  sh(code("generate mcp"))

  const agents="web/agents/agents.go"
  const first=read(agents).match(/^\s*\{Name: *"account\.read".*\n/m)[0]
  edit(agents,first,first+'\t{Name: "posts.read", Label: "See your posts"},\n\t{Name: "posts.write", Label: "Change your posts"},\n')
  edit(agents,"}, accounts)",code("Explain:")+"}, accounts, posts)")
  edit(agents,"import (\n",'import (\n\t"strings"\n\t"github.com/mbriggs/grail/model"\n')
  write("web/agents/posts.go",`package agents

import (
	"context"
	"database/sql"
	"regexp"
	"strconv"

	"example.com/blog/domain"
	"example.com/blog/domain/post"
	"github.com/mbriggs/grail/mcp"
	"github.com/mbriggs/grail/record"
)

${code("var posts = ")}
${code("var rename = ")}`)
  const test=code("mcptest.Connect(").trim().split("\n").join("\n\t")
  write("web/agents_guide_test.go",`package web_test

import (
	"testing"

	"example.com/blog/domain"
	"example.com/blog/web"
	"example.com/blog/web/agents"
	"example.com/blog/web/controllers"
	"github.com/mbriggs/grail/cache/memory"
	"github.com/mbriggs/grail/mcp/mcptest"
	"github.com/mbriggs/grail/oauth/oauthtest"
)

func TestAgentsGuide(t *testing.T) {
	db := requestDB(t)
	t.Setenv("OAUTH_ISSUER", "https://blog.example")
	ada, err := domain.CreateUser(t.Context(), db, "ada@example.org", "secret phrase")
	if err != nil {
		t.Fatal(err)
	}
	p := domain.Posts
	if _, err := p.Create(t.Context(), db, p.Title.Set("Herons"), p.Body.Set("Two."), p.UserID.Set(ada.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Create(t.Context(), db, p.Title.Set("Not yours"), p.Body.Set("Private.")); err != nil {
		t.Fatal(err)
	}
	server, err := controllers.NewOAuth(db, "https://blog.example", memory.NewCounters(1))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	${test}
	if post, err := p.Find(t.Context(), db, 1); err != nil || post.Title != "Three herons" {
		t.Fatal(post, err)
	}
	if answer := agent.Call("rename_post", map[string]any{"post": "post:2", "title": "Mine"}); answer.Code == "" {
		t.Fatal("changed somebody else's post")
	}
	if answer := agent.Call("rename_post", map[string]any{"post": "post:1", "title": " "}); answer.Code != "invalid_params" {
		t.Fatal(answer)
	}
	if answer := agent.Call("get", map[string]any{"ref": "post:2"}); answer.Code == "" {
		t.Fatal("read somebody else's post")
	}
}
`)
  sh("gofmt -w web && go vet ./web/... && go test -count=1 ./web -run '^(TestAgentsGuide|TestAgents)$'")
}
