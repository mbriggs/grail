import {pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit}=tools(app,run)
  const code=pick(chapter("api",11))
  sh(code("generate oauth"))

  const scopes="web/controllers/oauth_controller.go"
  const first=read(scopes).match(/^\s*\{Name: *"account\.read".*\n/m)[0]
  edit(scopes,first,first+code('Name: "posts.read"'))
  write("web/controllers/api/posts_controller.go",`package api

import (
	"context"
	"errors"
	"net/http"

	"example.com/blog/domain"
	"example.com/blog/domain/post"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/oauth"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

${code("type PostsController struct")}
${code("type postJSON struct")}
${code("type newPost struct")}
func (c *PostsController) Index(ctx context.Context) (web.Response, error) {
	${code("Limit(50)")}	if err != nil {
		return nil, err
	}
	list := []postJSON{}
	for _, post := range posts {
		list = append(list, postJSON{post.ID, post.Title})
	}
	return web.RenderJSON(list, http.StatusOK), nil
}

func Posts(db record.DB) web.Actions {
	return web.BindActions(PostsController{Controller{DB: db}}, web.Methods[*PostsController]{
		Index: (*PostsController).Index, Show: web.WithID((*PostsController).Show), Create: (*PostsController).Create,
	})
}
`)
  edit("web/oauth.go",'	routes.Resource("api/account", api.Account(app.DB))\n','	routes.Resource("api/account", api.Account(app.DB))\n'+code("routes.Resources("))
  edit("web/routes.go","web.App{","web.App{"+code("CORS:").trim()+" ")
  const test=code("oauthtest.Token(").trim().split("\n").join("\n\t")
  write("web/api_guide_test.go",`package web_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/web"
	"example.com/blog/web/controllers"
	"github.com/mbriggs/grail/cache/memory"
	"github.com/mbriggs/grail/oauth/oauthtest"
)

func TestAPIGuide(t *testing.T) {
	db := requestDB(t)
	t.Setenv("OAUTH_ISSUER", "https://blog.example")
	ada, err := domain.CreateUser(t.Context(), db, "ada@example.org", "secret phrase")
	if err != nil {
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
	if _, err := domain.Posts.Create(t.Context(), db, domain.Posts.Title.Set("Not yours"), domain.Posts.Body.Set("Private.")); err != nil {
		t.Fatal(err)
	}
	${test}
	if strings.Contains(w.Body.String(), "Not yours") {
		t.Fatal(w.Body)
	}

	send := func(token, method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "https://blog.example"+path, strings.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		r.Header.Set("Origin", "https://calendar.example")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatal(method, path, w.Code, w.Body)
		}
		return w
	}
	send("", "GET", "/api/posts", "", 401)
	send(token, "POST", "/api/posts", "{}", 403)
	if got := send(token, "GET", "/api/posts", "", 200).Header().Get("Access-Control-Allow-Origin"); got != "https://calendar.example" {
		t.Fatal(got)
	}
	writer := oauthtest.Token(t, server, db, "/api", ada.ID, "posts.read", "posts.write")
	var refused struct{ Errors map[string][]string }
	if err := json.Unmarshal(send(writer, "POST", "/api/posts", \`{"title":""}\`, 422).Body.Bytes(), &refused); err != nil || len(refused.Errors["title"]) != 1 {
		t.Fatal(refused, err)
	}
	if body := send(writer, "POST", "/api/posts", "{", 400).Body.String(); !strings.Contains(body, \`"error"\`) {
		t.Fatal(body)
	}
	if body := send(writer, "POST", "/api/posts", \`{"title":"Herons","body":"Two."}\`, 201).Body.String(); !strings.Contains(body, "Herons") {
		t.Fatal(body)
	}
}
`)
  sh("gofmt -w web && go vet ./web/... && go test -count=1 ./web -run '^(TestAPIGuide|TestConnectApp)$'")
}
